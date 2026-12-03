package worker

// PRD 8 (s10.1 / s10.5): several queues, each a Redis stream with the one consumer group. Real Redis and Postgres.

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/taskservice"
)

// twoQueues configures QUEUES for the test and restores the default afterwards. Stream names are unique per test run.
func twoQueues(t *testing.T) (string, string) {
	t.Helper()
	a, b := "p8a-"+ulid.Make().String(), "p8b-"+ulid.Make().String()
	if err := cache.ConfigureQueues(func(string) string { return a + "," + b }); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	t.Cleanup(func() {
		_ = cache.ConfigureQueues(func(string) string { return "" })
		cache.Client.Del(ctx, a, b)
	})
	return a, b
}

func TestConsumedQueues(t *testing.T) {
	a, b := twoQueues(t)
	env := func(v string) func(string) string { return func(string) string { return v } }
	if got := ConsumedQueues(env("")); len(got) != 2 {
		t.Fatalf("blank WORKER_QUEUES reads every configured queue, got %v", got)
	}
	if got := ConsumedQueues(env(b)); len(got) != 1 || got[0] != b {
		t.Fatalf("a subset is honoured, got %v", got)
	}
	if got := ConsumedQueues(env("typo," + a + "," + a)); len(got) != 1 || got[0] != a {
		t.Fatalf("an unknown name is dropped and duplicates collapse, got %v", got)
	}
	if got := ConsumedQueues(env("typo")); len(got) != 2 {
		t.Fatalf("a worker with no valid queue must not sit idle, got %v", got)
	}
}

func TestPublish_GoesToTheTasksOwnQueue(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	idA, err := PublishEnvelopeTo(ctx, a, cache.DeliveryEnvelope{JobID: "job-a"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := PublishEnvelopeTo(ctx, b, cache.DeliveryEnvelope{JobID: "job-b"}); err != nil {
		t.Fatal(err)
	}
	if _, err := PublishEnvelopeTo(ctx, "not-configured", cache.DeliveryEnvelope{JobID: "job-x"}); err != nil {
		t.Fatal(err)
	}
	la, _ := cache.Client.XLen(ctx, a).Result()
	lb, _ := cache.Client.XLen(ctx, b).Result()
	if la != 2 || lb != 1 {
		t.Fatalf("a=%d b=%d: a-task and the unknown-queue fallback go to the default (a), b-task to b", la, lb)
	}
	if msgs, _ := cache.Client.XRange(ctx, a, idA, idA).Result(); len(msgs) != 1 {
		t.Fatal("the returned id is the id in the task's own stream")
	}
}

func TestReadStreams_ReadsEveryConfiguredQueueAndReportsWhichOne(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	for _, q := range []string{a, b} {
		if err := ensureGroup(ctx, cache.Client, q, WorkerGroupA); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := PublishEnvelopeTo(ctx, b, cache.DeliveryEnvelope{JobID: "only-in-b"}); err != nil {
		t.Fatal(err)
	}
	res := ReadStreams(ctx, "p8-reader", []string{a, b}, WorkerGroupA)
	if len(res) != 1 || res[0].Stream != b || len(res[0].Messages) != 1 {
		t.Fatalf("the message sits in b and the read must say so: %+v", res)
	}
	cache.Client.XAck(ctx, b, WorkerGroupA, res[0].Messages[0].ID)
	if got := ReadStreams(ctx, "p8-reader", []string{a}, WorkerGroupA); len(got) != 0 {
		t.Fatalf("a worker limited to queue a must not see queue b: %+v", got)
	}
}

func TestReadStreams_HealsAMissingGroupOnEveryQueue(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	cache.Client.XGroupCreateMkStream(ctx, a, WorkerGroupA, "$")
	// b has no stream or group at all: the read fails with NOGROUP and must create the groups so the next read works
	ReadStreams(ctx, "p8-heal", []string{a, b}, WorkerGroupA)
	for _, q := range []string{a, b} {
		g, err := cache.Client.XInfoGroups(ctx, q).Result()
		if err != nil || len(g) != 1 {
			t.Fatalf("queue %s must have its group after the heal: %v %v", q, g, err)
		}
	}
}

func TestSampleQueue_NumbersAreSeparatePerQueue(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	for _, q := range []string{a, b} {
		if err := ensureGroup(ctx, cache.Client, q, WorkerGroupA); err != nil {
			t.Fatal(err)
		}
	}
	for i := 0; i < 3; i++ {
		if _, err := PublishEnvelopeTo(ctx, b, cache.DeliveryEnvelope{JobID: "lag-b"}); err != nil {
			t.Fatal(err)
		}
	}
	// one Running task per queue, and finished events for queue b only
	ja, jb := "p8-run-a-"+ulid.Make().String(), "p8-run-b-"+ulid.Make().String()
	database.DB.Create(&models.Task{JobId: ja, TaskName: "t", TaskType: "x", Queue: a, Status: "Running"})
	database.DB.Create(&models.Task{JobId: jb, TaskName: "t", TaskType: "x", Queue: b, Status: "Running"})
	now := time.Now().UTC()
	database.DB.Create(&models.EventEnvelope{EventID: ulid.Make().String(), JobId: jb, EventType: "task.failed", OccurredAt: now.Add(-time.Minute)})
	t.Cleanup(func() {
		database.DB.Where("job_id IN ?", []string{ja, jb}).Delete(&models.Task{})
		database.DB.Where("job_id IN ?", []string{ja, jb}).Delete(&models.EventEnvelope{})
	})

	qa, err := SampleQueue(ctx, a, 100)
	if err != nil {
		t.Fatal(err)
	}
	qb, err := SampleQueue(ctx, b, 100)
	if err != nil {
		t.Fatal(err)
	}
	if qa.QueueName != a || qb.QueueName != b {
		t.Fatalf("each sample carries its own queue name: %q %q", qa.QueueName, qb.QueueName)
	}
	if qa.StreamLength != 0 || qb.StreamLength != 3 || qb.LagCount != 3 || qa.LagCount != 0 {
		t.Fatalf("stream length and lag are per stream: a=%+v b=%+v", qa, qb)
	}
	if qa.RunningCount != 1 || qb.RunningCount != 1 {
		t.Fatalf("running is counted per queue (global would say 2): a=%d b=%d", qa.RunningCount, qb.RunningCount)
	}
	if qa.FailedPerMinute != 0 || qb.FailedPerMinute <= 0 {
		t.Fatalf("a failure in queue b must not show on queue a: a=%v b=%v", qa.FailedPerMinute, qb.FailedPerMinute)
	}
}

func TestStartReclaimer_WatchesEveryQueue(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	_, b := twoQueues(t)
	id := "p8-reclaimer-" + ulid.Make().String()
	go StartReclaimer(ctx, id)
	t.Cleanup(func() {
		cancel()
		database.DB.Unscoped().Where("worker_id = ?", id).Delete(&models.Worker{})
		database.DB.Unscoped().Where("worker_id = ?", id).Delete(&models.WorkerHeartbeat{})
	})
	// the reclaimer reaches the second queue only if it loops over all of them: it heals b's missing group
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if g, err := cache.Client.XInfoGroups(ctx, b).Result(); err == nil && len(g) == 1 {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("the reclaimer never reached the second queue")
}

func TestCreateTask_KeepsAConfiguredQueueAndDefaultsTheRest(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	mk := func(q string) models.Task {
		return taskservice.CreateTask_Direct(ctx, models.Task{TaskName: "p8", TaskType: "x", Queue: q, Payload: "{}"})
	}
	t1, t2, t3 := mk(b), mk(""), mk("nope")
	t.Cleanup(func() {
		for _, j := range []string{t1.JobId, t2.JobId, t3.JobId} {
			database.DB.Unscoped().Where("job_id = ?", j).Delete(&models.Task{})
		}
	})
	if t1.Queue != b || t2.Queue != a || t3.Queue != a {
		t.Fatalf("queues: %q %q %q (want %q %q %q)", t1.Queue, t2.Queue, t3.Queue, b, a, a)
	}
}

func TestEnsureQueues_GroupAndConsumerExistOnEveryQueue(t *testing.T) {
	ctx := context.Background()
	a, b := twoQueues(t)
	if err := ensureQueues(ctx, cache.Client, "p8-consumer", []string{a, b}, WorkerGroupA); err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{a, b} {
		c, err := cache.Client.XInfoConsumers(ctx, q, WorkerGroupA).Result()
		if err != nil || len(c) != 1 || c[0].Name != "p8-consumer" {
			t.Fatalf("queue %s must list the worker as a consumer before its first read: %v %v", q, c, err)
		}
	}
	if err := ensureQueues(ctx, cache.Client, "p8-consumer", []string{a, b}, WorkerGroupA); err != nil {
		t.Fatalf("running it again (a restart) must not fail: %v", err)
	}
}
