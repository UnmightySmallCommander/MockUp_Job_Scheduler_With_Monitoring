package models

import (
	"testing"
	"time"
)

// samples are NEWEST FIRST, 20s apart
func growthSamples(pending []int64, ingress, throughput float64) []QueueHealth {
	now := time.Now().UTC()
	out := make([]QueueHealth, len(pending))
	for i, p := range pending {
		out[i] = QueueHealth{PendingCount: p, IngressPerMinute: ingress, ThroughputPerMinute: throughput, SampledAt: now.Add(-time.Duration(i) * 20 * time.Second)}
	}
	return out
}

func TestQueueBacklogGrowth(t *testing.T) {
	tests := []struct {
		name    string
		samples []QueueHealth
		want    float64
	}{
		{"rising backlog, arrivals beat finishes", growthSamples([]int64{30, 22, 15, 9}, 10, 4), 6},
		{"too few samples is not a trend", growthSamples([]int64{30, 10}, 10, 4), 0},
		{"tiny queue is never growing", growthSamples([]int64{4, 3, 2}, 10, 4), 0},
		{"backlog falling", growthSamples([]int64{10, 20, 30}, 10, 4), 0},
		{"workers keep up", growthSamples([]int64{30, 22, 15}, 4, 10), 0},
		{"flat backlog", growthSamples([]int64{20, 20, 20}, 10, 4), 0},
	}
	for _, tt := range tests {
		if got := QueueBacklogGrowth(tt.samples); got != tt.want {
			t.Errorf("%s: got %v, want %v", tt.name, got, tt.want)
		}
	}
	same := growthSamples([]int64{30, 22, 15}, 10, 4)
	for i := range same {
		same[i].SampledAt = same[0].SampledAt
	}
	if got := QueueBacklogGrowth(same); got != 0 {
		t.Errorf("samples with no time between them cannot show a trend, got %v", got)
	}
}
