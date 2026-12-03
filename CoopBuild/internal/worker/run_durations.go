package worker

// PRD s24 Timeout Monitoring, s22 Stuck Job Detection (second trigger), s47 Monitoring Rules: per-job-type limits on how long a run may
// execute. MONITORING ONLY -- nothing here stops a handler. A run past a limit is flagged; the handler keeps running.
//
//	past expected_duration_seconds -> RUN_STUCK annotation (reason "exceeded_expected_duration")
//	past warning_after_seconds     -> APPROACHING_TIMEOUT annotation
//	past timeout_seconds           -> SLA_VIOLATED annotation (the alert rule file turns it into a RUN_TIMEOUT alert)
//
// The limits come from internal/monitorrules (job type beats default). A job type with none of the three set is not looked at.

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
	"MTL_Scheduler_PII_Test/internal/taskservice"
)

const (
	reasonExceededExpected = "exceeded_expected_duration"
	annApproachingTimeout  = "APPROACHING_TIMEOUT"
	annSLAViolated         = "SLA_VIOLATED"
)

// silentAfterFor is how long a Running run of this job type may go without a progress event before it is called silent
// (stuck or lost): the job type's stuck_after_seconds, else the environment setting, else 60 s.
func silentAfterFor(jobType string) time.Duration {
	if s := monitorrules.For(jobType).StuckAfterSeconds; s > 0 {
		return time.Duration(s) * time.Second
	}
	return runSilentAfter()
}

// allowedScheduleDelayFor is how late a schedule's next run may be before SCHEDULE_MISSED: allowed_schedule_delay_seconds, else 5 minutes.
func allowedScheduleDelayFor(jobType string) time.Duration {
	if s := monitorrules.For(jobType).AllowedScheduleDelaySeconds; s > 0 {
		return time.Duration(s) * time.Second
	}
	return missedOccurrenceThreshold
}

// annotationIsDurationBased reports whether a RUN_STUCK annotation was raised because the run passed its expected duration
// (as opposed to going silent). Such an annotation is not cleared by a fresh progress event.
func annotationIsDurationBased(a models.MonitoringAnnotation) bool {
	var ev struct {
		Reason string `json:"reason"`
	}
	_ = json.Unmarshal([]byte(a.Evidence), &ev)
	return a.Type == "RUN_STUCK" && ev.Reason == reasonExceededExpected
}

// limitsOf is a run's effective duration limits: its own execution_config, then its job type's, then the default.
func limitsOf(task models.Task) monitorrules.Effective {
	return monitorrules.ForRun(task.TaskType, taskservice.RunOverrideOf(task.ExecutionConfig))
}

// runElapsed is how long the run's newest attempt has been executing; ok is false when there is no started attempt to measure.
func runElapsed(ctx context.Context, jobID string, now time.Time) (time.Duration, models.Attempt, bool) {
	var attempt models.Attempt
	err := database.DB.WithContext(ctx).Where("job_id = ?", jobID).Order("created_at DESC").First(&attempt).Error
	if err != nil || attempt.StartedAt.IsZero() {
		return 0, attempt, false
	}
	return now.Sub(attempt.StartedAt), attempt, true
}

func ensureRunAnnotation(ctx context.Context, jobID, annotationType string, evidence map[string]interface{}) {
	var existing models.MonitoringAnnotation
	err := database.DB.WithContext(ctx).
		Where("subject_id = ? AND type = ? AND resolved_at IS NULL", jobID, annotationType).
		First(&existing).Error
	if err == nil {
		return
	}
	blob, _ := json.Marshal(evidence)
	annotation := models.MonitoringAnnotation{
		AnnotationID: ulid.Make().String(),
		Type:         annotationType,
		SubjectType:  "RUN",
		SubjectID:    jobID,
		DerivedAt:    time.Now().UTC(),
		Evidence:     string(blob),
	}
	if err := database.DB.WithContext(ctx).Create(&annotation).Error; err != nil {
		fmt.Println("Failed to create", annotationType, "annotation for task:", jobID, err)
	}
}

func checkRunDurations(ctx context.Context) error {
	var tasks []models.Task
	if err := database.DB.WithContext(ctx).Where("status = ?", "Running").Find(&tasks).Error; err != nil {
		fmt.Println("Failed to query running tasks for duration limits:", err)
		return err
	}

	now := time.Now().UTC()
	for _, task := range tasks {
		limits := limitsOf(task) // PRD s10.1: the run's own execution_config beats its job type's limits
		if limits.ExpectedDurationSeconds == 0 && limits.WarningAfterSeconds == 0 && limits.TimeoutSeconds == 0 {
			continue
		}
		elapsed, attempt, ok := runElapsed(ctx, task.JobId, now)
		if !ok {
			continue
		}
		stage := monitorrules.StageFor(limits, elapsed)
		if stage == monitorrules.StageOK {
			continue
		}
		evidence := map[string]interface{}{
			"job_type":                  task.TaskType,
			"elapsed_seconds":           int(elapsed.Seconds()),
			"expected_duration_seconds": limits.ExpectedDurationSeconds,
			"warning_after_seconds":     limits.WarningAfterSeconds,
			"timeout_seconds":           limits.TimeoutSeconds,
			"stage":                     stage,
		}

		// past the expected duration (and everything above it): stuck, provided the worker is still alive (a dead worker is RUN_LOST)
		if limits.ExpectedDurationSeconds > 0 {
			var hb models.WorkerHeartbeat
			hbErr := database.DB.WithContext(ctx).Where("worker_id = ?", attempt.WorkerId).Order("occurred_at DESC").First(&hb).Error
			if hbErr == nil && time.Since(hb.OccurredAt) < 5*time.Minute {
				stuck := map[string]interface{}{"reason": reasonExceededExpected}
				for k, v := range evidence {
					stuck[k] = v
				}
				ensureRunAnnotation(ctx, task.JobId, "RUN_STUCK", stuck)
			}
		}
		if stage == monitorrules.StageWarning || stage == monitorrules.StageTimedOut {
			ensureRunAnnotation(ctx, task.JobId, annApproachingTimeout, evidence)
		}
		if stage == monitorrules.StageTimedOut {
			ensureRunAnnotation(ctx, task.JobId, annSLAViolated, evidence)
		}
	}
	return nil
}

// resolveRunDurationAnnotations closes the duration annotations once they stop being true: the run finished, or a reloaded rule file
// no longer puts the run past that limit.
func resolveRunDurationAnnotations(ctx context.Context) {
	var open []models.MonitoringAnnotation
	if err := database.DB.WithContext(ctx).
		Where("type IN ? AND resolved_at IS NULL", []string{annApproachingTimeout, annSLAViolated, "RUN_STUCK"}).
		Find(&open).Error; err != nil {
		fmt.Println("Failed to query duration annotations:", err)
		return
	}
	now := time.Now().UTC()
	for _, a := range open {
		if a.Type == "RUN_STUCK" && !annotationIsDurationBased(a) {
			continue // the silence-based RUN_STUCK is resolved by resolveClearedAnnotations
		}
		var task models.Task
		if err := database.DB.WithContext(ctx).Where("job_id = ?", a.SubjectID).First(&task).Error; err != nil {
			continue
		}
		stillTrue := false
		if task.Status == "Running" {
			if elapsed, _, ok := runElapsed(ctx, task.JobId, now); ok {
				stage := monitorrules.StageFor(limitsOf(task), elapsed)
				switch a.Type {
				case "RUN_STUCK":
					stillTrue = stage != monitorrules.StageOK
				case annApproachingTimeout:
					stillTrue = stage == monitorrules.StageWarning || stage == monitorrules.StageTimedOut
				case annSLAViolated:
					stillTrue = stage == monitorrules.StageTimedOut
				}
			}
		}
		if !stillTrue {
			a.ResolvedAt = &now
			if err := database.DB.WithContext(ctx).Save(&a).Error; err != nil {
				fmt.Println("Failed to resolve", a.Type, "annotation:", a.AnnotationID, err)
			}
		}
	}
}
