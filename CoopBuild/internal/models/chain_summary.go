package models

import "time"

// PRD s60: the run summary a person reads first. For a chain of runs it says the final status, how many attempts there were, the total
// duration (from the first run's creation to the last run's finish), the duration of the final attempt alone, and every worker that
// touched it, in the order they claimed it.
type ChainSummary struct {
	Status               string     `json:"status"` // RFC state of the LAST run of the chain
	Runs                 int        `json:"runs"`
	Attempts             int        `json:"attempts"`
	TotalDurationSeconds *float64   `json:"total_duration_seconds"`         // nil until the last run has finished
	FinalAttemptSeconds  *float64   `json:"final_attempt_duration_seconds"` // nil until the last attempt has started and finished
	Workers              []string   `json:"workers"`
	PIIFindings          int        `json:"pii_findings"`
	PreviousFailures     int        `json:"previous_failures"` // failed runs before the last one
	Stages               []RunStage `json:"stages"`
}

// RunStage is one run's retry stage ("" when it has none).
type RunStage struct {
	RunID      string `json:"run_id"`
	RetryIndex int    `json:"retry_index"`
	Stage      string `json:"retry_stage"`
}

// SummarizeChain builds the summary. tasks are the runs of ONE chain; attempts are every attempt of those runs; piiFindings is how many
// findings those runs have. The order of the inputs does not matter.
func SummarizeChain(tasks []Task, attempts []Attempt, piiFindings int, now time.Time) ChainSummary {
	sum := ChainSummary{Workers: []string{}, Stages: []RunStage{}, PIIFindings: piiFindings, Attempts: len(attempts)}
	if len(tasks) == 0 {
		return sum
	}
	sorted := append([]Task(nil), tasks...)
	for i := 1; i < len(sorted); i++ { // insertion sort by retry index, then creation time: chains are a handful of runs
		for j := i; j > 0 && lessRun(sorted[j], sorted[j-1]); j-- {
			sorted[j], sorted[j-1] = sorted[j-1], sorted[j]
		}
	}
	first, last := sorted[0], sorted[len(sorted)-1]
	sum.Runs = len(sorted)

	hasRetry := map[string]bool{}
	for _, t := range sorted {
		if t.ParentRunId != "" && t.SourceRunId == "" {
			hasRetry[t.ParentRunId] = true
		}
	}
	for i, t := range sorted {
		isRetry := t.ParentRunId != "" && t.SourceRunId == ""
		sum.Stages = append(sum.Stages, RunStage{RunID: t.JobId, RetryIndex: t.RetryIndex, Stage: RetryStage(RetryStageInput{
			Status: t.Status, RetryIndex: t.RetryIndex, IsRetry: isRetry, HasRetry: hasRetry[t.JobId], RunAt: t.RunAt}, now)})
		if i < len(sorted)-1 && t.Status == "Failed" {
			sum.PreviousFailures++
		}
	}

	var lastRun Task = last
	sum.Status = RFCState(lastRun.Status, "", lastRun.RetryIndex)

	if !lastRun.FinishedAt.IsZero() && !first.CreatedAt.IsZero() && !lastRun.FinishedAt.Before(first.CreatedAt) {
		v := lastRun.FinishedAt.Sub(first.CreatedAt).Seconds()
		sum.TotalDurationSeconds = &v
	}

	// the final attempt: the one that claimed last
	var finalAttempt *Attempt
	ordered := append([]Attempt(nil), attempts...)
	for i := 1; i < len(ordered); i++ {
		for j := i; j > 0 && ordered[j].ClaimedAt.Before(ordered[j-1].ClaimedAt); j-- {
			ordered[j], ordered[j-1] = ordered[j-1], ordered[j]
		}
	}
	seen := map[string]bool{}
	for i := range ordered {
		a := ordered[i]
		if a.WorkerId != "" && !seen[a.WorkerId] {
			seen[a.WorkerId] = true
			sum.Workers = append(sum.Workers, a.WorkerId)
		}
		finalAttempt = &ordered[i]
	}
	if finalAttempt != nil && !finalAttempt.StartedAt.IsZero() && !finalAttempt.FinishedAt.IsZero() && !finalAttempt.FinishedAt.Before(finalAttempt.StartedAt) {
		v := finalAttempt.FinishedAt.Sub(finalAttempt.StartedAt).Seconds()
		sum.FinalAttemptSeconds = &v
	}
	return sum
}

func lessRun(a, b Task) bool {
	if a.RetryIndex != b.RetryIndex {
		return a.RetryIndex < b.RetryIndex
	}
	return a.CreatedAt.Before(b.CreatedAt)
}
