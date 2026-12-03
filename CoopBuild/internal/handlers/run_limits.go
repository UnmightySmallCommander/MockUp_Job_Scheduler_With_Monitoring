package handlers

import (
	"time"

	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
	"MTL_Scheduler_PII_Test/internal/taskservice"
)

// RunLimits (PRD s24, s47) is a run's per-job-type limits and where the run stands against them, worked out by the server so the
// browser only displays it. It is absent when the run's job type has no expected duration, warning or timeout set.
type RunLimits struct {
	ExpectedDurationSeconds int `json:"expected_duration_seconds"`
	WarningAfterSeconds     int `json:"warning_after_seconds"`
	TimeoutSeconds          int `json:"timeout_seconds"`
	// true when the run carries its own execution_config (PRD s10.1), which beats its job type's limits
	HasRunOverride bool `json:"has_run_override"`
	// null until an attempt has started
	ElapsedSeconds *int `json:"elapsed_seconds"`
	// NOT_STARTED | OK | PAST_EXPECTED | WARNING | TIMED_OUT. Judged on the run's execution time so far (running) or in total (finished).
	Stage string `json:"stage"`
}

// runLimitsFor takes a run and its attempts (oldest first) and returns its limits, or nil when none apply.
func runLimitsFor(task models.Task, attempts []models.Attempt, now time.Time) *RunLimits {
	eff := monitorrules.ForRun(task.TaskType, taskservice.RunOverrideOf(task.ExecutionConfig)) // PRD s10.1: the run's own limits win
	if eff.ExpectedDurationSeconds == 0 && eff.WarningAfterSeconds == 0 && eff.TimeoutSeconds == 0 {
		return nil
	}
	out := &RunLimits{
		ExpectedDurationSeconds: eff.ExpectedDurationSeconds,
		WarningAfterSeconds:     eff.WarningAfterSeconds,
		TimeoutSeconds:          eff.TimeoutSeconds,
		Stage:                   "NOT_STARTED",
		HasRunOverride:          task.ExecutionConfig != nil,
	}
	if len(attempts) == 0 {
		return out
	}
	latest := attempts[len(attempts)-1]
	if latest.StartedAt.IsZero() {
		return out
	}
	end := now
	if task.Status != "Running" {
		if latest.FinishedAt.IsZero() || latest.FinishedAt.Before(latest.StartedAt) {
			return out
		}
		end = latest.FinishedAt
	}
	elapsed := end.Sub(latest.StartedAt)
	secs := int(elapsed.Seconds())
	out.ElapsedSeconds = &secs
	out.Stage = monitorrules.StageFor(eff, elapsed)
	return out
}
