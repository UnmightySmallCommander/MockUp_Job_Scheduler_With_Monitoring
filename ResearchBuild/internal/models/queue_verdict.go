package models

import "fmt"

// QueueDegradedPendingThreshold is the pending-message count above which a queue is DEGRADED. It lives here, once: the monitoring sweep
// (queue.degraded events), the overview count, GET /queues and the dashboard (which shows what the server says) all read it, so the
// browser can never disagree with the server about what "degraded" means (RFC-009 §2, §25).
const QueueDegradedPendingThreshold = 20

// QueueVerdict is the server's judgement of one queue sample: HEALTHY or DEGRADED, with the numbers behind it (RFC-010 §9 evidence).
//
// Three things make a queue DEGRADED (RFC-009 s1 "is something wrong?"): too many delivered-but-unacknowledged messages, too many messages
// nobody has been handed yet (lag), or work waiting with no consumer at all. The third used to read HEALTHY, so a queue with no worker could
// look fine on the page while its alert was open.
func QueueVerdict(q QueueHealth) (health, reason string) {
	if q.PendingCount > QueueDegradedPendingThreshold {
		return "DEGRADED", fmt.Sprintf("%d messages pending (degraded above %d)", q.PendingCount, QueueDegradedPendingThreshold)
	}
	if q.LagCount > QueueDegradedPendingThreshold {
		return "DEGRADED", fmt.Sprintf("%d messages waiting to be delivered (degraded above %d)", q.LagCount, QueueDegradedPendingThreshold)
	}
	if q.ConsumerCount == 0 && (q.PendingCount > 0 || q.LagCount > 0) {
		return "DEGRADED", fmt.Sprintf("no consumers while %d messages wait", q.PendingCount+q.LagCount)
	}
	return "HEALTHY", fmt.Sprintf("%d messages pending (degraded above %d)", q.PendingCount, QueueDegradedPendingThreshold)
}
