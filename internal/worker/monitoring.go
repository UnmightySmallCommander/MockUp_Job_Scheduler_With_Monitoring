package worker

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"

	"github.com/oklog/ulid/v2"
	"gorm.io/gorm"
)

const (
	stuckThreshold                 = 60 * time.Second
	monitoringInterval             = 20 * time.Second
	workerHeartbeatFreshnessWindow = 30 * time.Second
	missedOccurrenceThreshold      = 5 * time.Minute
)

var (
	workerStatusMu   sync.Mutex
	lastWorkerStatus = make(map[string]string) // workerId -> "online" | "degraded" | "offline"
)

func checkWorkerStatusTransitions(ctx context.Context) error {
	heartbeats, err := newestHeartbeatPerWorker(ctx)
	if err != nil {
		fmt.Println("Failed to query worker heartbeats for status check:", err)
		return err
	}

	// RFC-010 §9: a worker that shut down on purpose is "stopped", not "offline" -- the latter is critical and pages someone.
	stopped := stoppedInstances(ctx)
	draining := drainingInstances(ctx) // RFC-010 §9: finishing its last task, no longer heartbeating on purpose

	seenWorker := make(map[string]bool)

	for _, hb := range heartbeats {
		if seenWorker[hb.WorkerId] {
			continue
		}
		seenWorker[hb.WorkerId] = true

		newStatus := workerStatusFor(time.Since(hb.OccurredAt))
		if draining[hb.InstanceId] {
			newStatus = "draining"
		}
		if stopped[hb.InstanceId] {
			newStatus = "stopped"
		}

		workerStatusMu.Lock()
		oldStatus, seen := lastWorkerStatus[hb.WorkerId]
		lastWorkerStatus[hb.WorkerId] = newStatus
		workerStatusMu.Unlock()

		if seen && oldStatus != newStatus {
			events.LogEvent(ctx, hb.WorkerId, "worker."+newStatus, "monitoring-sweep")
		}
	}

	return nil
}

func workerStatusFor(age time.Duration) string {
	if age > models.HeartbeatOfflineAfter {
		return "offline"
	}
	if age > models.HeartbeatDegradedAfter {
		return "degraded"
	}
	return "online"
}

// ---------- Sweep entry point ----------

func StartMonitoringSweep(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		failedChecks := 0
		checks := []func(context.Context) error{
			checkStuckTasks,
			checkLostTasks,
			checkRunDurations, // PRD s24/s22/s47: per-job-type duration limits
			checkDuplicateExecution,
			checkScheduleDrift,
			checkWorkerStatusTransitions,
			// RFC-010 §7: the two resource classes that had no live signal
			checkComponentInstanceTransitions,
			checkMonitoringHealthTransitions,
		}

		for _, check := range checks {
			if err := check(ctx); err != nil {
				failedChecks++
			}
		}

		totalChecks := len(checks)
		status := "DEGRADED"

		switch {
		case failedChecks == 0:
			status = "COMPLETE"
		case failedChecks == totalChecks:
			status = "UNKNOWN"
		case failedChecks < totalChecks/2:
			status = "PARTIAL"
		default:
			status = "DEGRADED"
		}

		health_sample := models.MonitoringHealth{
			Status:       status,
			FailedChecks: failedChecks,
			SampledAt:    time.Now().UTC(),
		}

		if err := database.DB.WithContext(ctx).Create(&health_sample).Error; err != nil {
			fmt.Println("Failed to create monitoring health:", err)

		}

		resolveClearedAnnotations(ctx, "RUN_STUCK")
		resolveClearedAnnotations(ctx, "RUN_LOST")
		resolveRunDurationAnnotations(ctx)
		resolveDuplicateExecutionAnnotations(ctx)
		resolveScheduleDriftAnnotations(ctx)

		// RFC-005 §7: bring every run projection's annotation and alert counts into line with the tables they come from
		events.RefreshRunProjectionCounts(ctx)

		// RFC-006 §32: is the policy file on disk still the policy that is active?
		checkPolicyDrift(ctx)

		time.Sleep(monitoringInterval)
	}
}

// ---------- RFC-005 §10 Stuck Detection ----------

func checkStuckTasks(ctx context.Context) error {
	var tasks []models.Task

	err := database.DB.WithContext(ctx).Where("status = ?", "Running").Find(&tasks).Error

	if err != nil {
		fmt.Println("Failed to query running tasks:", err)
		return err
	}

	for _, task := range tasks {
		// RFC-005 §8: the newest PROGRESS event; the 10-second attempt.heartbeat does not count (see newestProgressEvent)
		latestEvent, err := newestProgressEvent(ctx, task.JobId)

		if err != nil {
			fmt.Println("Failed to query latest event for task:", task.JobId, err)
			continue
		}

		var latest_attempt models.Attempt

		err = database.DB.WithContext(ctx).
			Where("job_id = ?", latestEvent.JobId).
			Order("created_at DESC").
			First(&latest_attempt).Error

		if err != nil {
			fmt.Println("Failed to query latest attempt for task:", task.JobId, err)
			continue
		}

		var latest_heartbeat models.WorkerHeartbeat

		err = database.DB.WithContext(ctx).
			Where("worker_id = ?", latest_attempt.WorkerId).
			Order("occurred_at DESC").
			First(&latest_heartbeat).Error

		if err != nil {
			fmt.Println("Failed to query latest heartbeat for worker:", latest_attempt.WorkerId, err)
			continue
		}

		taskIsStale := time.Since(latestEvent.OccurredAt) > silentAfterFor(task.TaskType)
		workerIsHealthy := time.Since(latest_heartbeat.OccurredAt) < models.HeartbeatOfflineAfter // PRD s15: the one configurable offline threshold (was a literal 5 minutes, the same number)

		if taskIsStale && workerIsHealthy {
			var existing models.MonitoringAnnotation
			notFoundErr := database.DB.WithContext(ctx).
				Where("subject_id = ? AND type = ? AND resolved_at IS NULL", task.JobId, "RUN_STUCK").
				First(&existing).Error

			if notFoundErr != nil {
				evidenceMap := map[string]interface{}{
					"last_event_at":     latestEvent.OccurredAt,
					"threshold_seconds": int(silentAfterFor(task.TaskType).Seconds()),
				}

				evidenceJSON, _ := json.Marshal(evidenceMap)

				new_annotation := models.MonitoringAnnotation{
					AnnotationID: ulid.Make().String(),
					Type:         "RUN_STUCK",
					SubjectType:  "RUN",
					SubjectID:    task.JobId,
					DerivedAt:    time.Now().UTC(),
					Evidence:     string(evidenceJSON),
				}

				if err := database.DB.WithContext(ctx).Create(&new_annotation).Error; err != nil {
					fmt.Println("Failed to create monitoring annotation for task:", task.JobId, err)
					continue
				}
			}
		}
	}

	return nil
}

// ---------- RFC-005 §11 Lost Detection ----------

func checkLostTasks(ctx context.Context) error {
	var tasks []models.Task

	err := database.DB.WithContext(ctx).Where("status = ?", "Running").Find(&tasks).Error

	if err != nil {
		fmt.Println("Failed to query lost tasks monitoring annotations:", err)
		return err
	}

	for _, task := range tasks {
		// RFC-005 §8: the newest PROGRESS event; the 10-second attempt.heartbeat does not count (see newestProgressEvent)
		latestEvent, err := newestProgressEvent(ctx, task.JobId)

		if err != nil {
			fmt.Println("Failed to query latest event for task:", task.JobId, err)
			continue
		}

		var latest_attempt models.Attempt

		err = database.DB.WithContext(ctx).
			Where("job_id = ?", latestEvent.JobId).
			Order("created_at DESC").
			First(&latest_attempt).Error

		if err != nil {
			fmt.Println("Failed to query latest attempt for task:", task.JobId, err)
			continue
		}

		var latest_heartbeat models.WorkerHeartbeat

		err = database.DB.WithContext(ctx).
			Where("worker_id = ?", latest_attempt.WorkerId).
			Order("occurred_at DESC").
			First(&latest_heartbeat).Error

		if err != nil {
			fmt.Println("Failed to query latest heartbeat for worker:", latest_attempt.WorkerId, err)
		}

		taskIsStale := time.Since(latestEvent.OccurredAt) > silentAfterFor(task.TaskType)
		workerIsUnhealthy := errors.Is(err, gorm.ErrRecordNotFound) || (err == nil && time.Since(latest_heartbeat.OccurredAt) > workerHeartbeatFreshnessWindow)

		if taskIsStale && workerIsUnhealthy {
			var existing models.MonitoringAnnotation
			notFoundErr := database.DB.WithContext(ctx).
				Where("subject_id = ? AND type = ? AND resolved_at IS NULL", task.JobId, "RUN_LOST").
				First(&existing).Error

			if notFoundErr != nil {
				evidenceMap := map[string]interface{}{
					"last_event_at":     latestEvent.OccurredAt,
					"threshold_seconds": int(silentAfterFor(task.TaskType).Seconds()),
				}

				evidenceJSON, _ := json.Marshal(evidenceMap)

				new_annotation := models.MonitoringAnnotation{
					AnnotationID: ulid.Make().String(),
					Type:         "RUN_LOST",
					SubjectType:  "RUN",
					SubjectID:    task.JobId,
					DerivedAt:    time.Now().UTC(),
					Evidence:     string(evidenceJSON),
				}

				if err := database.DB.WithContext(ctx).Create(&new_annotation).Error; err != nil {
					fmt.Println("Failed to create monitoring annotation for task:", task.JobId, err)
					continue
				}

				// RFC-010 §20: RUN_LOST is named in the "critical operational
				// change" tier, but until now this detector only wrote the
				// annotation row -- nothing announced it, so a lost run was
				// invisible on the live feed until somebody happened to reload a
				// page. Published inside the not-found branch, so a run that stays
				// lost across many sweeps produces one event, not one per sweep.
				events.LogEvent(ctx, task.JobId, "run.lost", "monitoring-sweep")
			}
		}
	}
	return nil
}

// ---------- Shared resolver for RUN_STUCK / RUN_LOST ----------

func resolveClearedAnnotations(ctx context.Context, annotationType string) {
	var annotationsHistory []models.MonitoringAnnotation

	err := database.DB.WithContext(ctx).
		Where("type = ? AND resolved_at IS NULL", annotationType).
		Find(&annotationsHistory).Error

	if err != nil {
		fmt.Println("Failed to query unresolved monitoring annotations:", err)
		return
	}

	for _, annotation := range annotationsHistory {
		var task models.Task

		err := database.DB.WithContext(ctx).
			Where("job_id = ?", annotation.SubjectID).
			First(&task).Error

		if err != nil {
			fmt.Println("Failed to query task:", annotation.SubjectID, err)
			continue
		}

		latestEvent, err := newestProgressEvent(ctx, annotation.SubjectID)

		if err != nil {
			fmt.Println("Failed to query latest event for task:", annotation.SubjectID, err)
			continue
		}

		isTerminal := task.Status == "Completed" || task.Status == "Failed" || task.Status == "Cancelled"
		isFreshAgain := time.Since(latestEvent.OccurredAt) < silentAfterFor(task.TaskType)
		if annotationIsDurationBased(annotation) {
			// a run that is over its expected duration does not stop being over it because it printed a progress line
			isFreshAgain = false
		}

		if isTerminal || isFreshAgain {
			now := time.Now().UTC()
			annotation.ResolvedAt = &now

			if err := database.DB.WithContext(ctx).Save(&annotation).Error; err != nil {
				fmt.Println("Failed to resolve monitoring annotation:", annotation.AnnotationID, err)
				continue
			}
		}
	}
}

// ---------- RFC-005 §12 Duplicate Execution Detection ----------

func checkDuplicateExecution(ctx context.Context) error {
	var results []struct {
		JobId string
		Count int64
	}

	err := database.DB.WithContext(ctx).Model(&models.Attempt{}).
		Select("job_id, count(*) as count").
		Where("status IN ?", []string{"Claimed", "Started"}).
		Group("job_id").
		Having("count(*) > 1").
		Find(&results).Error

	if err != nil {
		fmt.Println("Failed to query lost tasks monitoring annotations:", err)
		return err
	}

	for _, r := range results {
		var existing models.MonitoringAnnotation
		notFoundErr := database.DB.WithContext(ctx).
			Where("subject_id = ? AND type = ? AND resolved_at IS NULL", r.JobId, "RUN_DUPLICATE_SUSPECTED").
			First(&existing).Error

		if notFoundErr != nil {
			evidenceMap := map[string]interface{}{
				"active_attempt_count": r.Count,
			}

			evidenceJSON, _ := json.Marshal(evidenceMap)
			new_annotation := models.MonitoringAnnotation{
				AnnotationID: ulid.Make().String(),
				Type:         "RUN_DUPLICATE_SUSPECTED",
				SubjectType:  "RUN",
				SubjectID:    r.JobId,
				DerivedAt:    time.Now().UTC(),
				Evidence:     string(evidenceJSON),
			}

			if err := database.DB.WithContext(ctx).Create(&new_annotation).Error; err != nil {
				fmt.Println("Failed to create monitoring annotation for task:", r.JobId, err)
				continue
			}
		}
	}
	return nil
}

func resolveDuplicateExecutionAnnotations(ctx context.Context) {
	var annotations []models.MonitoringAnnotation
	database.DB.WithContext(ctx).
		Where("type = ? AND resolved_at IS NULL", "RUN_DUPLICATE_SUSPECTED").
		Find(&annotations)

	for _, a := range annotations {
		var count int64
		database.DB.WithContext(ctx).Model(&models.Attempt{}).
			Where("job_id = ? AND status IN ?", a.SubjectID, []string{"Claimed", "Started"}).
			Count(&count)

		if count <= 1 {
			now := time.Now().UTC()
			a.ResolvedAt = &now
			database.DB.WithContext(ctx).Save(&a)
		}
	}
}

// ---------- RFC-005 §13 Schedule Monitoring ----------

func checkScheduleDrift(ctx context.Context) error {
	var overdueSchedules []models.ScheduleDefinition

	// PRD s47: the allowed delay is per job type, so fetch everything that is overdue AT ALL and judge each against its own limit
	err := database.DB.WithContext(ctx).
		Where("enabled = ?", true).
		Where("next_run_at < ?", time.Now()).
		Find(&overdueSchedules).Error

	if err != nil {
		fmt.Println("Failed to query lost tasks monitoring annotations:", err)
		return err
	}

	for _, sched := range overdueSchedules {
		if time.Since(sched.NextRunAt) <= allowedScheduleDelayFor(sched.TaskType) {
			continue
		}
		var existing models.MonitoringAnnotation
		notFoundErr := database.DB.WithContext(ctx).
			Where("subject_type = ? AND subject_id = ? AND type = ? AND resolved_at IS NULL", "SCHEDULE", sched.ScheduleId, "SCHEDULE_MISSED").
			First(&existing).Error

		if notFoundErr != nil {
			evidenceMap := map[string]interface{}{
				"overdued_next_run_at": time.Since(sched.NextRunAt),
			}

			evidenceJSON, _ := json.Marshal(evidenceMap)
			new_annotation := models.MonitoringAnnotation{
				AnnotationID: ulid.Make().String(),
				Type:         "SCHEDULE_MISSED",
				SubjectType:  "SCHEDULE",
				SubjectID:    sched.ScheduleId,
				DerivedAt:    time.Now().UTC(),
				Evidence:     string(evidenceJSON),
			}

			if err := database.DB.WithContext(ctx).Create(&new_annotation).Error; err != nil {
				fmt.Println("Failed to create monitoring annotation for schedule:", sched.ScheduleId, err)
				continue
			}

			events.LogEvent(ctx, sched.ScheduleId, "schedule.missed", "monitoring-sweep")
		}
	}
	return nil
}

func resolveScheduleDriftAnnotations(ctx context.Context) {
	var annotations []models.MonitoringAnnotation
	database.DB.WithContext(ctx).
		Where("type = ? AND resolved_at IS NULL", "SCHEDULE_MISSED").
		Find(&annotations)

	for _, a := range annotations {
		var sched models.ScheduleDefinition
		database.DB.WithContext(ctx).Where("schedule_id = ?", a.SubjectID).First(&sched)

		if time.Since(sched.NextRunAt) < allowedScheduleDelayFor(sched.TaskType) {
			now := time.Now().UTC()
			a.ResolvedAt = &now
			database.DB.WithContext(ctx).Save(&a)

			events.LogEvent(ctx, a.SubjectID, "schedule.recovered", "monitoring-sweep")
		}
	}
}
