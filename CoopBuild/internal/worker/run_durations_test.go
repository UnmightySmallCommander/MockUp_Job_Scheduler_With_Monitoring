package worker

// PRD s24 / s22 / s47: per-job-type monitoring limits, on real Postgres. MONITORING ONLY: no test here expects a handler to be stopped.

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
)

func ip(n int) *int { return &n }

// useRules makes a rules file the active one for one test.
func useRules(t *testing.T, f monitorrules.File) {
	t.Helper()
	prev := monitorrules.Current()
	f.Kind, f.Metadata = "MonitoringRules", monitorrules.Metadata{Name: "test", Version: 1}
	monitorrules.Set(f)
	t.Cleanup(func() { monitorrules.Set(prev) })
}

// runningRun seeds a Running run of a job type whose newest attempt started `startedAgo` ago on a worker with a fresh heartbeat
// (unless workerAlive is false), and whose newest progress event is `lastEventAgo` old.
func runningRun(t *testing.T, jobType string, startedAgo, lastEventAgo time.Duration, workerAlive bool) models.Task {
	t.Helper()
	now := time.Now().UTC()
	task := models.Task{JobId: ulid.Make().String(), TaskName: "dur", TaskType: jobType, Status: "Running"}
	database.DB.Create(&task)
	workerID := "dur-w-" + ulid.Make().String()
	database.DB.Create(&models.Attempt{AttemptId: ulid.Make().String(), JobId: task.JobId, WorkerId: workerID, Status: "Started", StartedAt: now.Add(-startedAgo)})
	if workerAlive {
		database.DB.Create(&models.WorkerHeartbeat{WorkerId: workerID, InstanceId: ulid.Make().String(), OccurredAt: now})
	}
	database.DB.Create(&models.EventEnvelope{JobId: task.JobId, EventID: ulid.Make().String(), EventType: "task.started", OccurredAt: now.Add(-lastEventAgo), Producer: "worker"})
	t.Cleanup(func() {
		database.DB.Unscoped().Where("job_id = ?", task.JobId).Delete(&models.Task{})
		database.DB.Unscoped().Where("job_id = ?", task.JobId).Delete(&models.Attempt{})
		database.DB.Unscoped().Where("worker_id = ?", workerID).Delete(&models.WorkerHeartbeat{})
		database.DB.Unscoped().Where("job_id = ?", task.JobId).Delete(&models.EventEnvelope{})
		database.DB.Unscoped().Where("subject_id = ?", task.JobId).Delete(&models.MonitoringAnnotation{})
	})
	return task
}

func openAnnotations(jobID string) map[string]models.MonitoringAnnotation {
	var all []models.MonitoringAnnotation
	database.DB.Where("subject_id = ? AND resolved_at IS NULL", jobID).Find(&all)
	out := map[string]models.MonitoringAnnotation{}
	for _, a := range all {
		out[a.Type] = a
	}
	return out
}

func TestSilentAfter_UsesTheJobTypesStuckAfter(t *testing.T) {
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{
		Defaults: monitorrules.Settings{},
		JobTypes: map[string]monitorrules.Settings{"quick": {StuckAfterSeconds: ip(5)}},
	}})
	// last progress 20s ago: past quick's 5s, well inside the 60s everything else gets
	quick := runningRun(t, "quick", time.Minute, 20*time.Second, true)
	slow := runningRun(t, "slowtype", time.Minute, 20*time.Second, true)

	if err := checkStuckTasks(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := openAnnotations(quick.JobId)["RUN_STUCK"]; !ok {
		t.Error("a job type with stuck_after 5s must be RUN_STUCK after 20s of silence")
	}
	if _, ok := openAnnotations(slow.JobId)["RUN_STUCK"]; ok {
		t.Error("a job type with no stuck_after keeps the 60s default, so 20s of silence is not stuck")
	}
}

func TestSilentAfter_FallsBackToTheEnvironmentSetting(t *testing.T) {
	useRules(t, monitorrules.File{})
	t.Setenv("RUN_SILENT_AFTER_SECONDS", "7")
	if got := silentAfterFor("anything"); got != 7*time.Second {
		t.Fatalf("with no stuck_after in the file the old environment setting still applies, got %v", got)
	}
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{Defaults: monitorrules.Settings{StuckAfterSeconds: ip(9)}}})
	if got := silentAfterFor("anything"); got != 9*time.Second {
		t.Fatalf("a stuck_after in the file beats the environment setting, got %v", got)
	}
}

func TestCheckRunDurations_FlagsEachLimitOnceAndNeverStopsTheRun(t *testing.T) {
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{JobTypes: map[string]monitorrules.Settings{
		"report": {ExpectedDurationSeconds: ip(30), WarningAfterSeconds: ip(60), TimeoutSeconds: ip(90)},
	}}})
	ctx := context.Background()

	within := runningRun(t, "report", 20*time.Second, 5*time.Second, true)
	pastExpected := runningRun(t, "report", 40*time.Second, 5*time.Second, true)
	pastWarning := runningRun(t, "report", 70*time.Second, 5*time.Second, true)
	pastTimeout := runningRun(t, "report", 100*time.Second, 5*time.Second, true)
	otherType := runningRun(t, "unlimited", 10*time.Hour, 5*time.Second, true)

	checkRunDurations(ctx)
	checkRunDurations(ctx) // a second sweep must not duplicate anything

	has := func(task models.Task, typ string) bool { _, ok := openAnnotations(task.JobId)[typ]; return ok }
	if len(openAnnotations(within.JobId)) != 0 {
		t.Errorf("a run inside its limits gets nothing, got %v", openAnnotations(within.JobId))
	}
	if !has(pastExpected, "RUN_STUCK") || has(pastExpected, annApproachingTimeout) || has(pastExpected, annSLAViolated) {
		t.Errorf("past expected only: RUN_STUCK, not the warning or the SLA, got %v", openAnnotations(pastExpected.JobId))
	}
	if !has(pastWarning, "RUN_STUCK") || !has(pastWarning, annApproachingTimeout) || has(pastWarning, annSLAViolated) {
		t.Errorf("past warning: RUN_STUCK + APPROACHING_TIMEOUT, not the SLA, got %v", openAnnotations(pastWarning.JobId))
	}
	if !has(pastTimeout, annSLAViolated) || !has(pastTimeout, annApproachingTimeout) {
		t.Errorf("past timeout: SLA_VIOLATED (and APPROACHING_TIMEOUT), got %v", openAnnotations(pastTimeout.JobId))
	}
	if len(openAnnotations(otherType.JobId)) != 0 {
		t.Errorf("a job type with no limits is never flagged however long it runs, got %v", openAnnotations(otherType.JobId))
	}

	var n int64
	database.DB.Model(&models.MonitoringAnnotation{}).Where("subject_id = ? AND type = ?", pastTimeout.JobId, annSLAViolated).Count(&n)
	if n != 1 {
		t.Errorf("two sweeps must leave exactly one SLA_VIOLATED annotation, got %d", n)
	}

	// monitoring only: the run is still Running afterwards
	var after models.Task
	database.DB.Where("job_id = ?", pastTimeout.JobId).First(&after)
	if after.Status != "Running" {
		t.Errorf("monitoring must never stop a run, status is now %q", after.Status)
	}
}

func TestCheckRunDurations_ADeadWorkerIsLostNotStuck(t *testing.T) {
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{Defaults: monitorrules.Settings{ExpectedDurationSeconds: ip(30)}}})
	dead := runningRun(t, "report", 60*time.Second, 5*time.Second, false) // no heartbeat at all
	checkRunDurations(context.Background())
	if _, ok := openAnnotations(dead.JobId)["RUN_STUCK"]; ok {
		t.Error("with no live worker the run is RUN_LOST territory; the duration check must not call it stuck")
	}
}

func TestDurationAnnotations_ResolveWhenTheRunEndsOrTheLimitMoves(t *testing.T) {
	ctx := context.Background()
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{Defaults: monitorrules.Settings{ExpectedDurationSeconds: ip(30), WarningAfterSeconds: ip(60), TimeoutSeconds: ip(90)}}})

	finishes := runningRun(t, "report", 100*time.Second, 5*time.Second, true)
	moved := runningRun(t, "report", 100*time.Second, 5*time.Second, true)
	checkRunDurations(ctx)
	if len(openAnnotations(finishes.JobId)) != 3 || len(openAnnotations(moved.JobId)) != 3 {
		t.Fatalf("setup: expected 3 open annotations each, got %v / %v", openAnnotations(finishes.JobId), openAnnotations(moved.JobId))
	}

	// a fresh progress event does NOT clear the duration-based RUN_STUCK (it is about total time, not silence)
	database.DB.Create(&models.EventEnvelope{JobId: finishes.JobId, EventID: ulid.Make().String(), EventType: "task.progress", OccurredAt: time.Now().UTC(), Producer: "worker"})
	resolveClearedAnnotations(ctx, "RUN_STUCK")
	if _, ok := openAnnotations(finishes.JobId)["RUN_STUCK"]; !ok {
		t.Error("a progress line must not clear a RUN_STUCK raised for exceeding the expected duration")
	}

	// the run finishes: everything resolves
	database.DB.Model(&models.Task{}).Where("job_id = ?", finishes.JobId).Update("status", "Completed")
	resolveRunDurationAnnotations(ctx)
	if got := openAnnotations(finishes.JobId); len(got) != 0 {
		t.Errorf("a finished run must have no open duration annotations, got %v", got)
	}

	// the rule file is reloaded with a longer timeout: the SLA annotation stops being true, the others still are
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{Defaults: monitorrules.Settings{ExpectedDurationSeconds: ip(30), WarningAfterSeconds: ip(60), TimeoutSeconds: ip(600)}}})
	resolveRunDurationAnnotations(ctx)
	got := openAnnotations(moved.JobId)
	if _, ok := got[annSLAViolated]; ok {
		t.Error("after the timeout is raised above the run's age, SLA_VIOLATED must resolve")
	}
	if _, ok := got[annApproachingTimeout]; !ok {
		t.Error("the run is still past its warning, so APPROACHING_TIMEOUT stays open")
	}
}

func TestCheckScheduleDrift_UsesTheJobTypesAllowedDelay(t *testing.T) {
	ctx := context.Background()
	useRules(t, monitorrules.File{Spec: monitorrules.Spec{JobTypes: map[string]monitorrules.Settings{"urgent": {AllowedScheduleDelaySeconds: ip(10)}}}})
	mk := func(jobType string) models.ScheduleDefinition {
		s := models.ScheduleDefinition{ScheduleId: "dur-s-" + ulid.Make().String(), TaskType: jobType, Enabled: true, NextRunAt: time.Now().UTC().Add(-time.Minute)}
		database.DB.Create(&s)
		t.Cleanup(func() {
			database.DB.Unscoped().Where("schedule_id = ?", s.ScheduleId).Delete(&models.ScheduleDefinition{})
			database.DB.Unscoped().Where("subject_id = ?", s.ScheduleId).Delete(&models.MonitoringAnnotation{})
		})
		return s
	}
	urgent, ordinary := mk("urgent"), mk("ordinary")

	checkScheduleDrift(ctx)

	missed := func(s models.ScheduleDefinition) bool {
		var n int64
		database.DB.Model(&models.MonitoringAnnotation{}).Where("subject_id = ? AND type = ? AND resolved_at IS NULL", s.ScheduleId, "SCHEDULE_MISSED").Count(&n)
		return n > 0
	}
	if !missed(urgent) {
		t.Error("a job type allowed 10s of delay is missed after a minute")
	}
	if missed(ordinary) {
		t.Error("a job type with no setting keeps the 5 minute default, so one minute late is not missed")
	}
}
