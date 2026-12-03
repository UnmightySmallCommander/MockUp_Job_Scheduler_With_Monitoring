package models

// QueueTrend says whether a queue's backlog is growing, shrinking or steady, from its newest and oldest pending counts in the
// window. Fewer than two samples cannot show a direction, so that is "flat". It lives here, once: GET /queues computes it and the
// dashboard shows what the server says (RFC-009 §25, RFC-008).
func QueueTrend(newestPending, oldestPending int64, samples int) string {
	if samples < 2 {
		return "flat"
	}
	switch {
	case newestPending > oldestPending:
		return "up"
	case newestPending < oldestPending:
		return "down"
	default:
		return "flat"
	}
}
