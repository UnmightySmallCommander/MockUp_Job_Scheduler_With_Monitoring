package worker

// PRD Batch 3: trigger type and job definition at the schedule and retry creation paths (s9), the error code (s19), and a run's own
// limits being read by the PRD Batch 2 duration sweep (s10.1).

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
)

func TestFireSchedule_RunsAreTriggerScheduleKeyedByTheScheduleId(t *testing.T) {
	def := newSchedule(t, time.Minute, 60)
	fireSchedule(context.Background(), def)
	tasks := tasksOf(t, def.ScheduleId)
	if len(tasks) != 1 {
		t.Fatalf("expected one run, got %d", len(tasks))
	}
	if tasks[0].TriggerType != models.TriggerSchedule || tasks[0].JobDefinitionId != def.ScheduleId {
		t.Fatalf("a scheduled run is trigger SCHEDULE with its schedule id as definition, got %q / %q", tasks[0].TriggerType, tasks[0].JobDefinitionId)
	}
}

func retryChildOf(t *testing.T, parent models.Task) models.Task {
	t.Helper()
	var child models.Task
	if err := database.DB.Where("parent_run_id = ?", parent.JobId).First(&child).Error; err != nil {
		t.Fatalf("the failed run must have produced a retry child: %v", err)
	}
	t.Cleanup(func() { cleanupJobRows(child.JobId) })
	return child
}

func TestRetry_ChildIsTriggerRetryAndInheritsTheDefinitionMetadataAndLimits(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	timeout := 77
	task := newRunnableTask(t, "fail_retryable", "n", `{}`)
	database.DB.Model(&models.Task{}).Where("job_id = ?", task.JobId).Updates(map[string]interface{}{
		"trigger_type": models.TriggerAPI, "job_definition_id": "adhoc:original-type",
		"metadata": `{"customer":"c-1"}`, "execution_config": `{"timeout_seconds":77}`,
	})
	_ = timeout

	workerID := "prd3-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })
	ProcessTask(context.Background(), task.JobId, workerID)

	child := retryChildOf(t, task)
	if child.TriggerType != models.TriggerRetry {
		t.Errorf("a retry child is trigger RETRY, got %q", child.TriggerType)
	}
	if child.TaskType != "Default" || child.JobDefinitionId != "adhoc:original-type" {
		t.Errorf("the retry path resets the type to %q, but the definition is inherited: got type %q definition %q", "Default", child.TaskType, child.JobDefinitionId)
	}
	if child.Metadata["customer"] != "c-1" || child.ExecutionConfig == nil || child.ExecutionConfig.TimeoutSeconds == nil || *child.ExecutionConfig.TimeoutSeconds != 77 {
		t.Errorf("metadata and limit overrides carry to the retry, got %+v / %+v", child.Metadata, child.ExecutionConfig)
	}
}

func TestRetry_OfARunCreatedBeforeTheIdExistedDerivesItFromItsType(t *testing.T) {
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	task := newRunnableTask(t, "fail_retryable", "n", `{}`) // no job_definition_id stored, like every run from before this batch
	workerID := "prd3-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })
	ProcessTask(context.Background(), task.JobId, workerID)
	if child := retryChildOf(t, task); child.JobDefinitionId != "adhoc:fail_retryable" {
		t.Fatalf("definition %q, want adhoc:fail_retryable", child.JobDefinitionId)
	}
}

// ---------------------------------------------------------------------------
// error code
// ---------------------------------------------------------------------------

func runWithHandler(t *testing.T, h Handler) models.Attempt {
	t.Helper()
	useTestPolicy(t, artifactPolicy())
	fastProgress(t)
	taskType := "prd3_" + ulid.Make().String()
	RegisterHandler(taskType, h)
	task := newRunnableTask(t, taskType, "n", `{}`)
	workerID := "prd3-w-" + ulid.Make().String()
	RegisterWorkerCounter(workerID)
	t.Cleanup(func() { DeleteWorkerCounter(workerID) })
	ProcessTask(context.Background(), task.JobId, workerID)
	var attempt models.Attempt
	if err := database.DB.Where("job_id = ?", task.JobId).Order("created_at DESC").First(&attempt).Error; err != nil {
		t.Fatalf("no attempt: %v", err)
	}
	t.Cleanup(func() { database.DB.Unscoped().Where("job_id = ?", task.JobId).Delete(&models.Attempt{}) })
	return attempt
}

func TestErrorCode_AHandlersOwnCodeIsStoredCleaned(t *testing.T) {
	a := runWithHandler(t, func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
		return run.FinishWithCode(NonRetryableFailure, models.FailureDependencyError, "payment_declined", "no")
	})
	if a.ErrorCode != "PAYMENT_DECLINED" || a.FailureCategory != models.FailureDependencyError {
		t.Fatalf("code %q category %q, want PAYMENT_DECLINED / DEPENDENCY_ERROR", a.ErrorCode, a.FailureCategory)
	}
}

func TestErrorCode_DefaultsToTheCategory(t *testing.T) {
	a := runWithHandler(t, func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
		return run.Finish(NonRetryableFailure, models.FailureInvalidInput, "bad")
	})
	if a.ErrorCode != models.FailureInvalidInput {
		t.Fatalf("with no code supplied the code is the category, got %q", a.ErrorCode)
	}
}

func TestErrorCode_FreeTextIsDroppedNeverStored(t *testing.T) {
	a := runWithHandler(t, func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
		return run.FinishWithCode(NonRetryableFailure, models.FailureApplicationError, "card 4111-1111-1111-1111 declined for jane@example.com", "no")
	})
	if a.ErrorCode != models.FailureApplicationError {
		t.Fatalf("a code that is not a clean identifier must fall back to the category, got %q", a.ErrorCode)
	}
}

func TestErrorCode_ARetryableFailureCarriesItToo(t *testing.T) {
	a := runWithHandler(t, func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
		return run.FinishWithCode(RetryableFailure, models.FailureDependencyError, "UPSTREAM_503", "later")
	})
	if a.ErrorCode != "UPSTREAM_503" {
		t.Fatalf("the retryable path must record the code as well, got %q", a.ErrorCode)
	}
}

func TestErrorCode_ASucceededAttemptHasNone(t *testing.T) {
	a := runWithHandler(t, func(ctx context.Context, task models.Task, run *HandlerRun) HandlerResult {
		return run.Finish(Success, "", "fine")
	})
	if a.ErrorCode != "" {
		t.Fatalf("an attempt that did not fail has no error code, got %q", a.ErrorCode)
	}
}

func TestErrorCode_AnAbandonedAttemptsCodeIsItsCategory(t *testing.T) {
	attempt := models.Attempt{AttemptId: ulid.Make().String(), JobId: "prd3-" + ulid.Make().String(), WorkerId: "w", Status: "Started"}
	database.DB.Create(&attempt)
	t.Cleanup(func() { database.DB.Unscoped().Where("attempt_id = ?", attempt.AttemptId).Delete(&models.Attempt{}) })
	events.MarkAttemptAbandonedFor(context.Background(), &attempt, models.FailureWorkerFailure)
	var stored models.Attempt
	database.DB.Where("attempt_id = ?", attempt.AttemptId).First(&stored)
	if stored.ErrorCode != models.FailureWorkerFailure {
		t.Fatalf("code %q, want WORKER_FAILURE", stored.ErrorCode)
	}
}

// ---------------------------------------------------------------------------
// a run's own limits and the PRD 2 sweep
// ---------------------------------------------------------------------------

func TestRunDurations_ARunsOwnExecutionConfigBeatsItsJobTypesLimits(t *testing.T) {
	ctx := context.Background()
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{JobTypes: map[string]monitorrules.Settings{"report": {TimeoutSeconds: ip(600)}}}})

	plain := runningRun(t, "report", 40*time.Second, 5*time.Second, true)
	strict := runningRun(t, "report", 40*time.Second, 5*time.Second, true)
	database.DB.Model(&models.Task{}).Where("job_id = ?", strict.JobId).Update("execution_config", `{"timeout_seconds":30}`)
	onlyOwn := runningRun(t, "no-limits-type", 40*time.Second, 5*time.Second, true)
	database.DB.Model(&models.Task{}).Where("job_id = ?", onlyOwn.JobId).Update("execution_config", `{"timeout_seconds":30}`)

	checkRunDurations(ctx)

	if len(openAnnotations(plain.JobId)) != 0 {
		t.Errorf("a run under its type's 600s timeout is fine, got %v", openAnnotations(plain.JobId))
	}
	if _, ok := openAnnotations(strict.JobId)[annSLAViolated]; !ok {
		t.Error("the run's own 30s timeout must beat its type's 600s")
	}
	if _, ok := openAnnotations(onlyOwn.JobId)[annSLAViolated]; !ok {
		t.Error("a run can have limits even when its job type has none")
	}
}
