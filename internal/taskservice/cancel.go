package taskservice

import (
	"context"
	"errors"

	"gorm.io/gorm"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD s8 CANCELLED. A run is cancelled only BEFORE it starts (Pending or Queued). A run a worker is already executing is not stopped: this
// system cannot interrupt a handler part-way, and saying "cancelled" over work that is still running and may still finish would be false.
var (
	ErrRunNotFound     = errors.New("run not found")
	ErrRunRunning      = errors.New("the run is already running and cannot be cancelled")
	ErrRunFinished     = errors.New("the run has already finished")
	ErrRunAlreadyAbort = errors.New("the run is already cancelled")
)

// CancelRun cancels a run that has not started and returns it as it is afterwards. The error says why it could not be cancelled.
func CancelRun(ctx context.Context, runID string) (models.Task, error) {
	var task models.Task
	if err := database.DB.WithContext(ctx).Where("job_id = ?", runID).First(&task).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return models.Task{}, ErrRunNotFound
		}
		return models.Task{}, err
	}
	if !events.CancelRun(ctx, runID) {
		// It was not cancellable at the moment of the update. Re-read to say honestly why (it may have started a moment ago).
		if err := database.DB.WithContext(ctx).Where("job_id = ?", runID).First(&task).Error; err != nil {
			return models.Task{}, err
		}
		switch task.Status {
		case "Running":
			return task, ErrRunRunning
		case "Cancelled":
			return task, ErrRunAlreadyAbort
		default:
			return task, ErrRunFinished
		}
	}
	err := database.DB.WithContext(ctx).Where("job_id = ?", runID).First(&task).Error
	return task, err
}
