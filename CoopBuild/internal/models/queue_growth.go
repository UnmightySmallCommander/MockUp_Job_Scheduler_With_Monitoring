package models

import "time"

// PRD 1 (rate-based backlog detection): a queue with a few waiting jobs is normal; a queue whose backlog keeps rising
// because jobs arrive faster than they finish is the problem. QueueBacklogGrowth is the single home of that judgement.
const (
	// BacklogGrowthMinSamples is how many recent samples are needed before a trend is claimed.
	BacklogGrowthMinSamples = 3
	// BacklogGrowthMinPending ignores tiny queues: fewer waiting jobs than this is never "growing".
	BacklogGrowthMinPending = 5
)

// QueueBacklogGrowth takes samples of one queue ordered NEWEST FIRST and returns the net growth in jobs per minute
// (ingress minus throughput, averaged over the samples). It returns 0 unless: there are at least BacklogGrowthMinSamples
// samples spanning time, the newest pending count is at least BacklogGrowthMinPending and above the oldest sample's, and
// ingress exceeded throughput on average. Callers compare the result with the rule threshold.
func QueueBacklogGrowth(samples []QueueHealth) float64 {
	if len(samples) < BacklogGrowthMinSamples {
		return 0
	}
	newest, oldest := samples[0], samples[len(samples)-1]
	if !newest.SampledAt.After(oldest.SampledAt.Add(time.Second)) {
		return 0
	}
	if newest.PendingCount < BacklogGrowthMinPending || newest.PendingCount <= oldest.PendingCount {
		return 0
	}
	var net float64
	for _, s := range samples {
		net += s.IngressPerMinute - s.ThroughputPerMinute
	}
	net /= float64(len(samples))
	if net <= 0 {
		return 0
	}
	return net
}
