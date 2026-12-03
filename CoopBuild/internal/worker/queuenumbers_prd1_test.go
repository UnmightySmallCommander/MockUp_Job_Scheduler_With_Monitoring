package worker

// PRD 1: the queue numbers (lag, delivery count, running, rates) are recorded by the real sampler from real Redis/Postgres.

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"
	"github.com/redis/go-redis/v9"

	"MTL_Scheduler_PII_Test/internal/cache"
)

func ensureGroupT(t *testing.T, ctx context.Context) {
	t.Helper()
	err := cache.Client.XGroupCreateMkStream(ctx, cache.TaskStream, WorkerGroupA, "0").Err()
	if err != nil && err.Error() != "BUSYGROUP Consumer Group name already exists" {
		t.Fatalf("cannot create the consumer group: %v", err)
	}
}

func TestSampler_LagCountsJobsNeverHandedToAWorker(t *testing.T) {
	ctx := context.Background()
	ensureGroupT(t, ctx)
	// hand everything already in the stream to a consumer, so the group has delivered it all (lag 0 for a correct sampler)
	drain := func() {
		cache.Client.XReadGroup(ctx, &redis.XReadGroupArgs{Group: WorkerGroupA, Consumer: "prd1-lag", Streams: []string{cache.TaskStream, ">"}, Count: 100000, Block: -1})
	}
	drain()
	t.Cleanup(func() { cache.Client.XGroupDelConsumer(ctx, cache.TaskStream, WorkerGroupA, "prd1-lag") })
	var ids []string
	for i := 0; i < 2; i++ { // delivered jobs: they are pending, NOT lag
		id, err := cache.Client.XAdd(ctx, &redis.XAddArgs{Stream: cache.TaskStream, Values: map[string]interface{}{"k": "delivered-" + ulid.Make().String()}}).Result()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	drain()
	t.Cleanup(func() {
		cache.Client.XAck(ctx, cache.TaskStream, WorkerGroupA, ids...)
		cache.Client.XDel(ctx, cache.TaskStream, ids...)
	})
	before, err := SampleQueueHealth(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 4; i++ {
		id, err := cache.Client.XAdd(ctx, &redis.XAddArgs{Stream: cache.TaskStream, Values: map[string]interface{}{"k": "lag-" + ulid.Make().String()}}).Result()
		if err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}

	after, err := SampleQueueHealth(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	if before.LagCount != 0 {
		t.Fatalf("everything was delivered, so lag must be 0, got %d", before.LagCount)
	}
	if after.LagCount != 4 {
		t.Fatalf("four undelivered jobs (and two delivered ones that must not count) must give lag 4, got %d", after.LagCount)
	}
	if after.PendingCount != before.PendingCount {
		t.Fatalf("undelivered jobs are lag, not pending (%d -> %d)", before.PendingCount, after.PendingCount)
	}
}

func TestSampler_MaxDeliveryCountShowsRedelivery(t *testing.T) {
	ctx := context.Background()
	ensureGroupT(t, ctx)
	id, err := cache.Client.XAdd(ctx, &redis.XAddArgs{Stream: cache.TaskStream, Values: map[string]interface{}{"k": "dlv-" + ulid.Make().String()}}).Result()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cache.Client.XAck(ctx, cache.TaskStream, WorkerGroupA, id)
		cache.Client.XDel(ctx, cache.TaskStream, id)
	})
	// first delivery goes to consumer A, then it is claimed by B: delivery count becomes 2
	cache.Client.XReadGroup(ctx, &redis.XReadGroupArgs{Group: WorkerGroupA, Consumer: "prd1-a", Streams: []string{cache.TaskStream, ">"}, Count: 1000, Block: -1})
	if err := cache.Client.XClaim(ctx, &redis.XClaimArgs{Stream: cache.TaskStream, Group: WorkerGroupA, Consumer: "prd1-b", MinIdle: 0, Messages: []string{id}}).Err(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		cache.Client.XGroupDelConsumer(ctx, cache.TaskStream, WorkerGroupA, "prd1-a")
		cache.Client.XGroupDelConsumer(ctx, cache.TaskStream, WorkerGroupA, "prd1-b")
	})

	sample, err := SampleQueueHealth(ctx, 1000)
	if err != nil {
		t.Fatal(err)
	}
	if sample.MaxDeliveryCount < 2 {
		t.Fatalf("a job delivered twice must show a max delivery count of at least 2, got %d", sample.MaxDeliveryCount)
	}
}

func TestSampler_RatesCountOnlyTheirOwnEventTypeInsideTheWindow(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	before, err := SampleQueueHealth(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	add := func(eventType string, ago time.Duration) {
		seedEvent(t, "prd1-"+ulid.Make().String(), eventType, now.Add(-ago))
	}
	for i := 0; i < 5; i++ {
		add("task.published", 20*time.Second)
	}
	add("task.published", 9*time.Minute) // outside the window
	add("task.failed", time.Minute)
	add("task.failed", 2*time.Minute)
	add("task.retry_scheduled", time.Minute)
	add("task.completed", time.Minute) // a different type, must not leak into the other rates

	after, err := SampleQueueHealth(ctx, 100)
	if err != nil {
		t.Fatal(err)
	}
	w := throughputWindow.Minutes()
	near := func(name string, got, want float64) {
		if got < want-0.001 || got > want+0.001 {
			t.Errorf("%s grew by %.4f, want %.4f", name, got, want)
		}
	}
	near("ingress", after.IngressPerMinute-before.IngressPerMinute, 5/w)
	near("failed", after.FailedPerMinute-before.FailedPerMinute, 2/w)
	near("retries", after.RetriesPerMinute-before.RetriesPerMinute, 1/w)
}
