package worker

import (
	"context"
	"log/slog"
	"strings"

	"MTL_Scheduler_PII_Test/internal/cache"

	"github.com/redis/go-redis/v9"
)

// ConsumedQueues is the queues this worker reads (PRD s10.1 / s10.5): WORKER_QUEUES, a comma list that must be a subset of the
// configured QUEUES, or all configured queues when it is blank. A name that is not configured is ignored with a warning; if nothing valid is
// left the worker reads every configured queue, so a typo never leaves a worker idle.
func ConsumedQueues(getenv func(string) string) []string {
	all := cache.AllowedQueues()
	raw := strings.TrimSpace(getenv("WORKER_QUEUES"))
	if raw == "" {
		return all
	}
	var out []string
	seen := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		n := strings.TrimSpace(part)
		if seen[n] {
			continue
		}
		if !cache.ValidQueue(n) {
			slog.Warn("WORKER_QUEUES names a queue that is not in QUEUES, ignored", "queue", n)
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	if len(out) == 0 {
		return all
	}
	return out
}

// ensureQueues creates the consumer group on every queue this worker reads AND registers the worker as a consumer there. Without the
// second part a queue shows "no consumer" (a false alert) until the worker's first read reaches it, which can be a while if it is busy.
func ensureQueues(ctx context.Context, rdb *redis.Client, consumer string, queues []string, group string) error {
	var first error
	for _, q := range queues {
		if err := ensureGroup(ctx, rdb, q, group); err != nil {
			if first == nil {
				first = err
			}
			continue
		}
		if err := rdb.XGroupCreateConsumer(ctx, q, group, consumer).Err(); err != nil && first == nil {
			first = err
		}
	}
	return first
}
