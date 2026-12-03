package worker

import (
	"MTL_Scheduler_PII_Test/internal/runlog"
	"context"
	"errors"
	"time"

	"gorm.io/gorm"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// prepareRecovery runs before the reclaimer reprocesses a message. It returns false when the message
// must be left pending (the task's owner still looks alive, or the facts could not be read), true when
// it is safe to reprocess.
//
// Before this existed a reclaimed task whose worker had died was never run again: ProcessTask saw the
// dead worker's unfinished attempt, took it for a duplicate delivery and returned, and ProcessStream
// then acknowledged the message anyway.
//
// RFC-001 §6: when ownership is lost, the old attempt becomes ABANDONED and transport recovery creates
// another attempt for the SAME run. It is abandoned BEFORE the new attempt is claimed, so the run never
// has two unfinished attempts (RUN_DUPLICATE_SUSPECTED would otherwise fire).
func prepareRecovery(ctx context.Context, jobId string) int {
	var task models.Task
	if err := database.DB.WithContext(ctx).Where("job_id = ?", jobId).First(&task).Error; err != nil {
		return 0 // ProcessTask reports a missing task itself
	}

	var unfinished []models.Attempt
	if err := database.DB.WithContext(ctx).
		Where("job_id = ? AND status IN ?", jobId, []string{"Claimed", "Started"}).
		Find(&unfinished).Error; err != nil {
		runlog.Ctx{RunID: jobId, JobType: task.TaskType}.Error("recovery: could not read attempts, leaving the message pending", "error", err)
		return 2
	}

	gone := make([]bool, len(unfinished))
	for i := range unfinished {
		gone[i] = attemptOwnerGone(ctx, unfinished[i])

		// ADAPTIVE-RECOVERY STUDY, 2026-11-06: the arm may override SILENCE and
		// nothing else. If the claiming instance has been superseded, the
		// worker that holds this attempt is provably gone and every signal the
		// scorer can see describes its replacement. Deferring on that evidence
		// would strand work the baseline recovers correctly — a regression
		// caused by the method, on a condition that has nothing to do with the
		// signals, and silent.
		if gone[i] && !attemptOwnerSuperseded(ctx, unfinished[i]) && armDefersRecovery(ctx, jobId, unfinished[i]) {
			gone[i] = false
		}
	}

	plan := models.PlanRecovery(task.Status, gone)

	if plan.Run {
		return 1
	}

	if plan.Wait {
		return 2
	}

	if plan.Abandon {
		for i := range unfinished {
			runlog.Ctx{RunID: jobId, AttemptID: unfinished[i].AttemptId, WorkerID: unfinished[i].WorkerId, JobType: task.TaskType}.
				Warn("recovery: abandoning an attempt whose worker is gone")
			events.MarkAttemptAbandonedFor(ctx, &unfinished[i], models.FailureWorkerFailure)
		}
		return 3
	}

	return 0
}

// attemptOwnerGone collects the evidence about the worker that claimed an attempt. If the evidence
// cannot be read it assumes the worker is alive: running the work twice is worse than waiting.
func attemptOwnerGone(ctx context.Context, attempt models.Attempt) bool {
	var evidence models.OwnerEvidence

	var heartbeat models.WorkerHeartbeat
	err := database.DB.WithContext(ctx).Where("worker_id = ?", attempt.WorkerId).Order("occurred_at DESC").First(&heartbeat).Error
	if err == nil {
		evidence.LastHeartbeatAt = &heartbeat.OccurredAt
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false
	}

	var worker models.Worker
	err = database.DB.WithContext(ctx).Where("worker_id = ?", attempt.WorkerId).Order("started_at DESC").First(&worker).Error
	if err == nil {
		evidence.CurrentInstanceStartedAt = &worker.StartedAt
	} else if !errors.Is(err, gorm.ErrRecordNotFound) {
		return false
	}

	return models.AttemptOwnerGone(attempt.ClaimedAt, evidence, time.Now().UTC(), workerHeartbeatFreshnessWindow)
}

func attemptOwnerSuperseded(ctx context.Context, attempt models.Attempt) bool {
	var worker models.Worker
	err := database.DB.WithContext(ctx).
		Where("worker_id = ?", attempt.WorkerId).
		Order("started_at DESC").
		First(&worker).Error
	if err != nil {
		// RecordNotFound: no instance to compare against, so nothing supersedes
		// it. Any other error: the database is unreadable, which attemptOwnerGone
		// already treats as "assume alive".
		return false
	}
	return worker.StartedAt.After(attempt.ClaimedAt)
}
