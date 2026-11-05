package models

import (
	"testing"
	"time"
)

func TestRFCState_CancelledRunIsCancelled(t *testing.T) {
	if got := RFCState("Cancelled", "", 0); got != "CANCELLED" {
		t.Fatalf("got %q", got)
	}
}

func TestRetryStage_EverySevenStagesAndTheTwoEndStates(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	future, past := now.Add(time.Minute), now.Add(-time.Minute)
	for name, tt := range map[string]struct {
		in   RetryStageInput
		want string
	}{
		"first run, nothing to say":              {RetryStageInput{Status: "Completed"}, ""},
		"first run failed, no retry":             {RetryStageInput{Status: "Failed"}, ""},
		"first run running":                      {RetryStageInput{Status: "Running"}, ""},
		"failed run with a retry run: scheduled": {RetryStageInput{Status: "Failed", HasRetry: true}, RetryStageScheduled},
		"retry not due yet: waiting":             {RetryStageInput{Status: "Pending", IsRetry: true, RetryIndex: 1, RunAt: future}, RetryStageWaiting},
		"retry due, not queued: created":         {RetryStageInput{Status: "Pending", IsRetry: true, RetryIndex: 1, RunAt: past}, RetryStageCreated},
		"retry due exactly now: created":         {RetryStageInput{Status: "Pending", IsRetry: true, RetryIndex: 1, RunAt: now}, RetryStageCreated},
		"retry queued":                           {RetryStageInput{Status: "Queued", IsRetry: true, RetryIndex: 1}, RetryStageQueued},
		"retry executing":                        {RetryStageInput{Status: "Running", IsRetry: true, RetryIndex: 1}, RetryStageExecuting},
		"retry succeeded":                        {RetryStageInput{Status: "Completed", IsRetry: true, RetryIndex: 2}, RetryStageSucceeded},
		"retry failed, budget spent: exhausted":  {RetryStageInput{Status: "Failed", IsRetry: true, RetryIndex: MaxRetries}, RetryStageExhausted},
		"retry failed, another coming":           {RetryStageInput{Status: "Failed", IsRetry: true, RetryIndex: 1, HasRetry: true}, RetryStageScheduled},
		"retry failed permanently":               {RetryStageInput{Status: "Failed", IsRetry: true, RetryIndex: 1}, RetryStageFailed},
		"retry cancelled":                        {RetryStageInput{Status: "Cancelled", IsRetry: true, RetryIndex: 1}, RetryStageCancelled},
		"a rerun is not a retry":                 {RetryStageInput{Status: "Pending", IsRetry: false, RunAt: future}, ""},
	} {
		if got := RetryStage(tt.in, now); got != tt.want {
			t.Errorf("%s: got %q want %q", name, got, tt.want)
		}
	}
}

func TestParseRetryDelay(t *testing.T) {
	env := func(v string) func(string) string { return func(string) string { return v } }
	for _, tt := range []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{"", RetryDelay, false}, {"  ", RetryDelay, false}, {"300", 5 * time.Minute, false}, {"0", 0, false}, {"86400", 24 * time.Hour, false},
		{"86401", 0, true}, {"-1", 0, true}, {"5m", 0, true}, {"1.5", 0, true},
	} {
		got, err := ParseRetryDelay(env(tt.in))
		if (err != nil) != tt.wantErr || (err == nil && got != tt.want) {
			t.Errorf("%q: got %v, %v", tt.in, got, err)
		}
		if err != nil && !containsStr(err.Error(), EnvRetryDelaySeconds) {
			t.Errorf("%q: the error must name the setting: %v", tt.in, err)
		}
	}
}

func TestConfigureRetryDelay_ChangesNothingOnAnError(t *testing.T) {
	old := RetryDelay
	defer func() { RetryDelay = old }()
	if err := ConfigureRetryDelay(func(string) string { return "nope" }); err == nil || RetryDelay != old {
		t.Fatalf("an invalid value must be refused and change nothing (err=%v delay=%v)", err, RetryDelay)
	}
	if err := ConfigureRetryDelay(func(string) string { return "300" }); err != nil || RetryDelay != 5*time.Minute {
		t.Fatalf("a valid value must apply (err=%v delay=%v)", err, RetryDelay)
	}
}

func containsStr(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}

// PRD s60, to the second. 10:00:00 created ... 10:00:45 failed, retry in 5m, 10:05:46 claimed by worker-12, 10:06:13 completed.
func TestSummarizeChain_ThePRDExampleScenario(t *testing.T) {
	d := func(h, m, s int) time.Time { return time.Date(2026, 1, 1, h, m, s, 0, time.UTC) }
	run1 := Task{JobId: "run-901", Status: "Failed", RetryIndex: 0, ExecutionChainId: "c", FinishedAt: d(10, 0, 45)}
	run1.CreatedAt = d(10, 0, 0)
	run2 := Task{JobId: "run-902", Status: "Completed", RetryIndex: 1, ParentRunId: "run-901", ExecutionChainId: "c", RunAt: d(10, 5, 45), FinishedAt: d(10, 6, 13)}
	run2.CreatedAt = d(10, 0, 45)
	a1 := Attempt{JobId: "run-901", WorkerId: "worker-07", Status: "Failed", ClaimedAt: d(10, 0, 1), StartedAt: d(10, 0, 1), FinishedAt: d(10, 0, 45)}
	a2 := Attempt{JobId: "run-902", WorkerId: "worker-12", Status: "Succeeded", ClaimedAt: d(10, 5, 46), StartedAt: d(10, 5, 46), FinishedAt: d(10, 6, 13)}

	// in the "wrong" order on purpose: the summary must not depend on input order
	s := SummarizeChain([]Task{run2, run1}, []Attempt{a2, a1}, 1, d(10, 7, 0))

	if s.Status != "SUCCEEDED" || s.Attempts != 2 || s.Runs != 2 || s.PIIFindings != 1 || s.PreviousFailures != 1 {
		t.Fatalf("headline wrong: %+v", s)
	}
	if s.TotalDurationSeconds == nil || *s.TotalDurationSeconds != 373 { // 6m13s
		t.Fatalf("total duration %v, want 373 (6m13s)", s.TotalDurationSeconds)
	}
	if s.FinalAttemptSeconds == nil || *s.FinalAttemptSeconds != 27 {
		t.Fatalf("final attempt %v, want 27", s.FinalAttemptSeconds)
	}
	if len(s.Workers) != 2 || s.Workers[0] != "worker-07" || s.Workers[1] != "worker-12" {
		t.Fatalf("workers %v", s.Workers)
	}
	if len(s.Stages) != 2 || s.Stages[0].Stage != RetryStageScheduled || s.Stages[1].Stage != RetryStageSucceeded {
		t.Fatalf("stages %+v", s.Stages)
	}
}

func TestSummarizeChain_UnfinishedAndEmptyAndRepeatedWorker(t *testing.T) {
	d := func(m, s int) time.Time { return time.Date(2026, 1, 1, 10, m, s, 0, time.UTC) }
	if s := SummarizeChain(nil, nil, 0, d(0, 0)); s.Runs != 0 || s.Workers == nil || s.Stages == nil {
		t.Fatalf("an empty chain must still give empty lists, not nil: %+v", s)
	}
	run := Task{JobId: "r", Status: "Running"}
	run.CreatedAt = d(0, 0)
	a := Attempt{JobId: "r", WorkerId: "w", Status: "Started", ClaimedAt: d(0, 1), StartedAt: d(0, 1)}
	s := SummarizeChain([]Task{run}, []Attempt{a}, 0, d(0, 30))
	if s.Status != "RUNNING" || s.TotalDurationSeconds != nil || s.FinalAttemptSeconds != nil {
		t.Fatalf("a running run has no durations yet: %+v", s)
	}
	// the same worker twice is listed once
	b := Attempt{JobId: "r", WorkerId: "w", ClaimedAt: d(0, 5)}
	if s := SummarizeChain([]Task{run}, []Attempt{a, b}, 0, d(1, 0)); len(s.Workers) != 1 {
		t.Fatalf("workers %v", s.Workers)
	}
}

// A rerun that somebody asked for carries parent_run_id AND source_run_id. It is not a retry, so it must not make the failed run read
// "scheduled" and must not get a retry stage of its own.
func TestSummarizeChain_ARerunIsNotARetry(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	failed := Task{JobId: "a", Status: "Failed"}
	rerun := Task{JobId: "b", Status: "Pending", ParentRunId: "a", SourceRunId: "a", RetryIndex: 1, RunAt: now.Add(time.Hour)}
	s := SummarizeChain([]Task{failed, rerun}, nil, 0, now)
	if s.Stages[0].Stage != "" || s.Stages[1].Stage != "" {
		t.Fatalf("stages %+v", s.Stages)
	}
}

// "Previous failures" counts the runs BEFORE the last one: a chain that ended in failure does not count its final failure as a previous one.
func TestSummarizeChain_PreviousFailuresExcludeTheLastRun(t *testing.T) {
	now := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	r0 := Task{JobId: "r0", Status: "Failed"}
	r1 := Task{JobId: "r1", Status: "Failed", RetryIndex: 1, ParentRunId: "r0"}
	r2 := Task{JobId: "r2", Status: "Failed", RetryIndex: 2, ParentRunId: "r1"}
	if s := SummarizeChain([]Task{r0, r1, r2}, nil, 0, now); s.PreviousFailures != 2 || s.Status != "FAILED" {
		t.Fatalf("%+v", s)
	}
}
