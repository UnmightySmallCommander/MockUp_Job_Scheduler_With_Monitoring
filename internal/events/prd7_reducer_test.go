package events

import "testing"

// PRD 7: a cancelled run is terminal. A late task.started or task.queued cannot reopen it, and the projection says Cancelled.
func TestReduceRun_CancelledIsTerminalAndNotReopened(t *testing.T) {
	p := fold(RunEvent{"task.created", at(0)}, RunEvent{"task.queued", at(1)}, RunEvent{"task.cancelled", at(2)})
	if p.CurrentStatus != "Cancelled" || p.CompletedAt.IsZero() {
		t.Fatalf("got status %q completed %v", p.CurrentStatus, p.CompletedAt)
	}
	p = fold(RunEvent{"task.created", at(0)}, RunEvent{"task.cancelled", at(2)}, RunEvent{"task.started", at(3)}, RunEvent{"task.queued", at(4)})
	if p.CurrentStatus != "Cancelled" {
		t.Fatalf("a late start must not reopen a cancelled run, got %q", p.CurrentStatus)
	}
	// and a recovery event does not turn it back into Queued
	if p := fold(RunEvent{"task.cancelled", at(1)}, RunEvent{"task.recovery_started", at(2)}); p.CurrentStatus != "Cancelled" {
		t.Fatalf("got %q", p.CurrentStatus)
	}
}

func TestReduceRun_CancelledThenCompletedIsFlaggedNotSilentlyOverwritten(t *testing.T) {
	p := fold(RunEvent{"task.cancelled", at(1)}, RunEvent{"task.completed", at(2)})
	if p.CurrentStatus != "Cancelled" || !p.Contradicted {
		t.Fatalf("status %q contradicted %v", p.CurrentStatus, p.Contradicted)
	}
}

// A run that failed and got a retry logs task.retry_scheduled instead of task.failed. Its projection must say Failed, not stay on Running.
func TestReduceRun_RetryScheduledMeansTheRunFailed(t *testing.T) {
	p := fold(RunEvent{"task.created", at(0)}, RunEvent{"task.queued", at(1)}, RunEvent{"task.started", at(2)}, RunEvent{"task.retry_scheduled", at(3)})
	if p.CurrentStatus != "Failed" || p.CompletedAt.IsZero() {
		t.Fatalf("status %q completed %v", p.CurrentStatus, p.CompletedAt)
	}
}
