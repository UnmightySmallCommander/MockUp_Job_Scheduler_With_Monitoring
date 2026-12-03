package worker

import (
	"context"
	"fmt"
	"sync"
	"time"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"

	"github.com/redis/go-redis/v9"
	"gorm.io/gorm"
)

const (
	queuehealthInterval = 20 * time.Second //random time lol
)

var (
	queueStatusMu   sync.Mutex
	lastQueueStatus = make(map[string]string) // queueName -> "healthy" | "degraded"

	// RFC-010 §20: previous consumer count per queue, used only to detect the
	// crossing to and from zero -- never displayed anywhere itself.
	consumerCountMu   sync.Mutex
	lastConsumerCount = make(map[string]int)
)

func queueStatusFor(q models.QueueHealth) string {
	if health, _ := models.QueueVerdict(q); health == "DEGRADED" {
		return "degraded"
	}
	return "healthy"
}

// RFC-003 §10 Pending Delivery Monitoring / §11 Queue Health Signals: raw
// facts about the stream/consumer group, exposed for Monitoring to interpret
// — this function does not decide "backlog" or "degraded", it just reports.
func SampleQueueHealth(ctx context.Context, sampleSize int64) (models.QueueHealth, error) {
	return SampleQueue(ctx, cache.DefaultQueue(), sampleSize)
}

// SampleQueue is SampleQueueHealth for one named queue (PRD s10.1 / s10.5): its own stream, lag, consumers and, when several queues are
// configured, its own running count and per-minute rates (joined to the task's queue). With one queue the figures are the global ones, as before.
func SampleQueue(ctx context.Context, queue string, sampleSize int64) (models.QueueHealth, error) {
	rdb := cache.Client
	scope := ""
	if len(cache.AllowedQueues()) > 1 {
		scope = queue
	}

	count, err := rdb.XLen(ctx, queue).Result()
	if err != nil {
		return models.QueueHealth{}, err
	}

	pending, err := rdb.XPending(ctx, queue, WorkerGroupA).Result()
	if err != nil {
		return models.QueueHealth{}, err
	}

	pendingExt, err := rdb.XPendingExt(ctx, &redis.XPendingExtArgs{
		Stream: queue,
		Group:  WorkerGroupA,
		Start:  "-",
		End:    "+",
		Count:  sampleSize,
	}).Result()
	if err != nil {
		return models.QueueHealth{}, err
	}

	var oldestPendingAge time.Duration
	var maxDeliveries int64

	for _, p := range pendingExt {
		if p.Idle > oldestPendingAge {
			oldestPendingAge = p.Idle
		}
		if p.RetryCount > maxDeliveries {
			maxDeliveries = p.RetryCount
		}
	}

	lag := streamLag(ctx, rdb, queue)

	consumers, err := rdb.XInfoConsumers(ctx, queue, WorkerGroupA).Result()
	if err != nil {
		return models.QueueHealth{}, err
	}

	now := time.Now().UTC()

	var running int64
	runQ := database.DB.WithContext(ctx).Model(&models.Task{}).Where("status = ?", "Running")
	if scope != "" {
		runQ = queueTasks(runQ, scope)
	}
	runQ.Count(&running)

	result := models.QueueHealth{
		QueueName:               queue,
		StreamLength:            count,
		PendingCount:            pending.Count,
		OldestPendingAgeSeconds: int64(oldestPendingAge.Seconds()),
		ConsumerCount:           len(consumers),
		SampledAt:               now,

		ThroughputPerMinute: throughputScoped(ctx, now, scope),

		LagCount:         lag,
		MaxDeliveryCount: maxDeliveries,
		RunningCount:     running,
		IngressPerMinute: eventsScoped(ctx, now, "task.published", scope),
		FailedPerMinute:  eventsScoped(ctx, now, "task.failed", scope),
		RetriesPerMinute: eventsScoped(ctx, now, "task.retry_scheduled", scope),
	}

	return result, nil
}

func StartQueueHealth(ctx context.Context) {
	for {
		select { // RFC-004 §10 Graceful Shutdown: stop starting new reclaim batches once shutdown is signaled
		case <-ctx.Done():
			return
		default:
		}

		for _, queue := range cache.AllowedQueues() {
			sampleAndRecord(ctx, queue)
		}
		time.Sleep(queuehealthInterval)
	}
}

// sampleAndRecord takes one sample of a queue, stores it and publishes the status and consumer crossings.
func sampleAndRecord(ctx context.Context, queue string) {
	{
		QueueHealth, err := SampleQueue(ctx, queue, 100)
		if err != nil {
			fmt.Println("FAILED TO SAMPLE QUEUE HEALTH: ", err)
			if cache.IsUnavailable(err) {
				events.LogEventEvery(ctx, events.RedisDownEventEvery, "system", "redis.unavailable", "queue-monitor")
			}
			return
		}

		err2 := database.DB.WithContext(ctx).Create(&QueueHealth).Error
		if err2 != nil {
			fmt.Println("FAILED TO WRITE QUEUE HEALTH: ", err)
			if cache.IsUnavailable(err) {
				events.LogEventEvery(ctx, events.RedisDownEventEvery, "system", "redis.unavailable", "queue-monitor")
			}
			return
		}

		newStatus := queueStatusFor(QueueHealth)

		queueStatusMu.Lock()
		oldStatus, seen := lastQueueStatus[QueueHealth.QueueName]
		lastQueueStatus[QueueHealth.QueueName] = newStatus
		queueStatusMu.Unlock()

		if seen && oldStatus != newStatus {
			events.LogEvent(ctx, QueueHealth.QueueName, "queue."+newStatus, "queue-monitor")
		}

		// RFC-010 §20: QUEUE_NO_CONSUMER is in the critical tier. A queue with
		// zero consumers is not draining at all, which is materially different
		// from merely "degraded". Only the CROSSING is published -- a queue
		// that legitimately sits idle with no consumers produces one event,
		// not one per sample.
		consumerCountMu.Lock()
		previousConsumers, consumersSeen := lastConsumerCount[QueueHealth.QueueName]
		lastConsumerCount[QueueHealth.QueueName] = QueueHealth.ConsumerCount
		consumerCountMu.Unlock()

		if consumersSeen && previousConsumers > 0 && QueueHealth.ConsumerCount == 0 {
			events.LogEvent(ctx, QueueHealth.QueueName, "queue.no_consumer", "queue-monitor")
		}
		if consumersSeen && previousConsumers == 0 && QueueHealth.ConsumerCount > 0 {
			events.LogEvent(ctx, QueueHealth.QueueName, "queue.consumer_restored", "queue-monitor")
		}
	}
}

// throughputWindow is how far back the throughput estimate looks.
const throughputWindow = 5 * time.Minute

// throughputPerMinute takes a context and the current time and returns how many runs finished (task.completed or
// task.failed) per minute over the last throughputWindow, counted from the event log. RFC-005 §7 Queue Projection asks for
// "throughput estimates"; this is an estimate of finished work, not of publishes.
func throughputPerMinute(ctx context.Context, now time.Time) float64 { return throughputScoped(ctx, now, "") }

// queueTasks limits a tasks query to one queue. A task from before queues existed has an empty queue and belongs to the default one.
func queueTasks(q *gorm.DB, queue string) *gorm.DB {
	if queue == cache.DefaultQueue() {
		return q.Where("queue = ? OR queue = ''", queue)
	}
	return q.Where("queue = ?", queue)
}

// queueJobIDs is the sub-select of job ids that belong to a queue.
func queueJobIDs(ctx context.Context, queue string) *gorm.DB {
	return queueTasks(database.DB.WithContext(ctx).Model(&models.Task{}).Select("job_id"), queue)
}

// throughputScoped is throughputPerMinute for one queue; scope "" counts every queue.
func throughputScoped(ctx context.Context, now time.Time, scope string) float64 {
	var finished int64
	q := database.DB.WithContext(ctx).Model(&models.EventEnvelope{}).
		Where("event_type IN ? AND occurred_at >= ? AND occurred_at <= ?", []string{"task.completed", "task.failed"}, now.Add(-throughputWindow), now)
	if scope != "" {
		q = q.Where("job_id IN (?)", queueJobIDs(ctx, scope))
	}
	q.Count(&finished)

	return float64(finished) / throughputWindow.Minutes()
}

// LagCap bounds the lag count so a huge undelivered backlog cannot make the sampler slow; a value equal to LagCap means "at least".
const LagCap = 10000

// streamLag counts stream entries the consumer group has not been handed yet (entries after its last-delivered id). It is
// computed with XRANGE rather than the Redis 7 "lag" field so it is never "unknown" (that field is nil after deletes/trims).
func streamLag(ctx context.Context, rdb *redis.Client, queue string) int64 {
	groups, err := rdb.XInfoGroups(ctx, queue).Result()
	if err != nil {
		return 0
	}
	for _, g := range groups {
		if g.Name != WorkerGroupA {
			continue
		}
		start := "-"
		if g.LastDeliveredID != "" && g.LastDeliveredID != "0-0" {
			start = "(" + g.LastDeliveredID
		}
		entries, err := rdb.XRangeN(ctx, queue, start, "+", LagCap).Result()
		if err != nil {
			return 0
		}
		return int64(len(entries))
	}
	return 0
}

// eventsPerMinute counts one event type over throughputWindow, per minute.
func eventsPerMinute(ctx context.Context, now time.Time, eventType string) float64 {
	return eventsScoped(ctx, now, eventType, "")
}

// eventsScoped is eventsPerMinute for one queue; scope "" counts every queue.
func eventsScoped(ctx context.Context, now time.Time, eventType, scope string) float64 {
	var n int64
	q := database.DB.WithContext(ctx).Model(&models.EventEnvelope{}).
		Where("event_type = ? AND occurred_at >= ? AND occurred_at <= ?", eventType, now.Add(-throughputWindow), now)
	if scope != "" {
		q = q.Where("job_id IN (?)", queueJobIDs(ctx, scope))
	}
	q.Count(&n)
	return float64(n) / throughputWindow.Minutes()
}
