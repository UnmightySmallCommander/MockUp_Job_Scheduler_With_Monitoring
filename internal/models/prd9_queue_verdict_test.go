package models

import "testing"

// RFC-009 s1 "is something wrong?": a queue with work waiting and nobody to take it is DEGRADED, not HEALTHY.
func TestQueueVerdict_NoConsumersWithWorkWaitingIsDegraded(t *testing.T) {
	T := int64(QueueDegradedPendingThreshold)
	cases := []struct {
		name string
		q    QueueHealth
		want string
	}{
		{"idle, no consumers, nothing waiting", QueueHealth{ConsumerCount: 0}, "HEALTHY"},
		{"consumers, a little waiting", QueueHealth{ConsumerCount: 1, PendingCount: 3, LagCount: 3}, "HEALTHY"},
		{"no consumers, pending", QueueHealth{ConsumerCount: 0, PendingCount: 1}, "DEGRADED"},
		{"no consumers, lag only", QueueHealth{ConsumerCount: 0, LagCount: 1}, "DEGRADED"},
		{"pending over the threshold", QueueHealth{ConsumerCount: 2, PendingCount: T + 1}, "DEGRADED"},
		{"pending exactly at the threshold", QueueHealth{ConsumerCount: 2, PendingCount: T}, "HEALTHY"},
		{"lag over the threshold", QueueHealth{ConsumerCount: 2, LagCount: T + 1}, "DEGRADED"},
		{"lag exactly at the threshold", QueueHealth{ConsumerCount: 2, LagCount: T}, "HEALTHY"},
	}
	for _, c := range cases {
		if got, reason := QueueVerdict(c.q); got != c.want || reason == "" {
			t.Errorf("%s: %s %q, want %s", c.name, got, reason, c.want)
		}
	}
}
