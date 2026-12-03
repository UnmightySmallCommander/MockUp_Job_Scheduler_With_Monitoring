package models

import "time"

// PRD s20 Retry Visibility: "Monitoring must distinguish retry scheduled / waiting / run created / queued / executing / succeeded / exhausted."
// The stage is DERIVED from facts the system already stores, never stored itself, so it cannot disagree with the run.
//
//	scheduled  a failed run whose retry run has been created (shown on the failed run: "a retry is on its way")
//	waiting    a retry run that exists but is not due yet (its run_at is in the future)
//	created    a retry run that is due and has not been queued yet
//	queued     a retry run that is queued
//	executing  a retry run that a worker is running
//	succeeded  a retry run that completed
//	exhausted  a retry run that failed with the retry budget spent
//
// "failed" is not one of the PRD's seven: it is a retry run that failed and will not be retried again (a permanent failure), and
// "cancelled" is a retry run cancelled before it started. Both are real end states and calling them anything else would mislead.
const (
	RetryStageScheduled = "scheduled"
	RetryStageWaiting   = "waiting"
	RetryStageCreated   = "created"
	RetryStageQueued    = "queued"
	RetryStageExecuting = "executing"
	RetryStageSucceeded = "succeeded"
	RetryStageExhausted = "exhausted"
	RetryStageFailed    = "failed"
	RetryStageCancelled = "cancelled"
)

// RetryStageInput is what the stage is worked out from.
type RetryStageInput struct {
	Status     string
	RetryIndex int
	IsRetry    bool      // created as an automatic retry (parent_run_id set, source_run_id empty)
	HasRetry   bool      // a retry run of THIS run exists
	RunAt      time.Time // when the run may start
}

// RetryStage returns the stage word, or "" when the run has nothing to say about retries (an ordinary first run, or a first run that
// failed permanently and has no retry).
func RetryStage(in RetryStageInput, now time.Time) string {
	if !in.IsRetry {
		if in.Status == "Failed" && in.HasRetry {
			return RetryStageScheduled
		}
		return ""
	}
	switch in.Status {
	case "", "Pending":
		if in.RunAt.After(now) {
			return RetryStageWaiting
		}
		return RetryStageCreated
	case "Queued":
		return RetryStageQueued
	case "Running":
		return RetryStageExecuting
	case "Completed":
		return RetryStageSucceeded
	case "Cancelled":
		return RetryStageCancelled
	case "Failed":
		if in.HasRetry {
			return RetryStageScheduled // a retry of a retry: this run failed and another is on its way
		}
		if in.RetryIndex >= MaxRetries {
			return RetryStageExhausted
		}
		return RetryStageFailed
	}
	return ""
}
