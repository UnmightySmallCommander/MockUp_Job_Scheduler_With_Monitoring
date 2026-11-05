package handlers

import (
	"testing"
	"time"

	"MTL_Scheduler_PII_Test/internal/models"
)

func TestAttemptDuration_UnfinishedOrUnstartedIsZeroNotAnOverflow(t *testing.T) {
	now := time.Now().UTC()
	for name, tt := range map[string]struct {
		a    models.Attempt
		want time.Duration
	}{
		"finished":       {models.Attempt{StartedAt: now, FinishedAt: now.Add(3 * time.Second)}, 3 * time.Second},
		"still running":  {models.Attempt{StartedAt: now}, 0},
		"claimed only":   {models.Attempt{}, 0},
		"finish < start": {models.Attempt{StartedAt: now, FinishedAt: now.Add(-time.Second)}, 0},
	} {
		if got := attemptDuration(tt.a); got != tt.want {
			t.Errorf("%s: got %v want %v", name, got, tt.want)
		}
	}
}
