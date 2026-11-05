package prd7_test

// PRD s60, the example end-to-end scenario, against the real Postgres, the real Redis, the real scheduler loop and the real worker code.
//
// What is REAL: the retry delay setting (5 minutes), the retry run the worker creates with run_at = failure + 5m, the scheduler loop that
// queues and publishes it, ProcessTask for both attempts under two worker names, the PII scan of the payload, and the summary API.
// What is NOT real: the 5 minutes themselves. The test does not wait: after checking run_at is 5 minutes ahead it moves run_at to the
// past, which is exactly what five minutes passing would do to the row. The handler of the retry run is swapped for a quick one.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	"MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/handlers"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
	"MTL_Scheduler_PII_Test/internal/taskservice"
	"MTL_Scheduler_PII_Test/internal/worker"
)

var once sync.Once

func setup(t *testing.T) {
	t.Helper()
	once.Do(func() {
		os.Setenv("PII_FINGERPRINT_KEY", "0123456789abcdef0123456789abcdef")
		os.Setenv("PII_ENCR_KEY", "fedcba9876543210fedcba9876543210")
		godotenv.Load("../../../.env")
		database.ConnectDatabase()
		cache.ConnectRedis()
		if err := database.DB.AutoMigrate(&models.Task{}, &models.ExecutionChain{}, &models.PIIRecord{}, &models.PIIVault{}, &models.EventEnvelope{},
			&models.RunProjection{}, &models.Attempt{}, &models.AuditRecord{}, &models.MonitoringAnnotation{}, &models.Alert{}, &models.ExecutionArtifact{},
			&models.Worker{}, &models.WorkerHeartbeat{}, &models.QueueHealth{}, &models.ScheduleDefinition{}, &models.ScheduleSnapshot{},
			&models.ScheduleOccurrence{}, &models.ScheduleProjection{}, &models.MonitoringHealth{}, &models.PolicyActivation{}, &models.PolicyRevision{}); err != nil {
			panic(err)
		}
		gin.SetMode(gin.TestMode)
	})
}

func emailPolicy() *models.PIIPolicy {
	var p models.PIIPolicy
	p.Metadata.Name, p.Metadata.Version, p.Metadata.Checksum = "prd7", 1, "prd7"
	p.Spec.EvaluationMode = "FIRST_MATCH"
	p.Spec.Defaults.Action = "OBSERVE"
	p.Spec.Detectors = []models.DetectorDefinition{{ID: "email", PIIType: "EMAIL_ADDRESS", Type: "REGEX", Enabled: true, Pattern: `[^\s@"]+@[^\s@"]+\.[^\s@"]+`, MinimumConfidence: 1}}
	p.Spec.Rules = []models.PolicyRule{{ID: "r", Priority: 1, Match: models.MatchConditions{PIITypes: []string{"EMAIL_ADDRESS"}}, Action: models.PolicyAction{Type: "REDACT"}}}
	return &p
}

func summaryOf(t *testing.T, runID string) models.ChainSummary {
	t.Helper()
	r := gin.New()
	r.GET("/runs/:run_id/summary", handlers.GetRunSummary)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/runs/"+runID+"/summary", nil))
	if w.Code != 200 {
		t.Fatalf("summary %d %s", w.Code, w.Body.String())
	}
	var got struct {
		Summary models.ChainSummary `json:"summary"`
	}
	json.Unmarshal(w.Body.Bytes(), &got)
	return got.Summary
}

func stagesOf(s models.ChainSummary) []string {
	out := []string{}
	for _, st := range s.Stages {
		out = append(out, st.Stage)
	}
	return out
}

func eq(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func TestPRDExampleScenario_FailRetryAfterFiveMinutesSucceed(t *testing.T) {
	setup(t)
	database.DB.Exec("DELETE FROM tasks")
	database.DB.Exec("DELETE FROM attempts")
	cache.Client.Del(context.Background(), cache.TaskStream)
	prev := pii.LoadedPolicy.Load()
	pii.LoadedPolicy.Store(emailPolicy())
	oldDelay := models.RetryDelay
	models.RetryDelay = 5 * time.Minute
	t.Cleanup(func() {
		pii.LoadedPolicy.Store(prev)
		models.RetryDelay = oldDelay
		database.DB.Exec("DELETE FROM tasks")
		database.DB.Exec("DELETE FROM attempts")
		database.DB.Exec("DELETE FROM execution_artifacts")
	})
	worker.RegisterHandler("prd7_quick_ok", func(ctx context.Context, task models.Task, run *worker.HandlerRun) worker.HandlerResult {
		return run.Finish(worker.Success, "", "statement generated")
	})

	// 1. "Generate monthly customer statement", with an email in the payload. It fails once, then works.
	run := taskservice.CreateTask_Direct(context.Background(), models.Task{TaskName: "monthly statement", TaskType: "fail_retryable", Queue: "tasks:stream",
		Payload: `{"customer":{"email":"somchai@example.com"}}`})
	if run.JobId == "" || run.Status == "Blocked" {
		t.Fatalf("the run was not created: %+v", run)
	}
	for _, w := range []string{"worker-07", "worker-12"} {
		worker.RegisterWorkerCounter(w)
		defer worker.DeleteWorkerCounter(w)
	}

	// 2. worker-07 claims and runs it: attempt 1 fails, and the retry run is created five minutes out.
	worker.ProcessTask(context.Background(), run.JobId, "worker-07")
	var child models.Task
	if err := database.DB.Where("parent_run_id = ?", run.JobId).First(&child).Error; err != nil {
		t.Fatalf("a retry run must exist: %v", err)
	}
	var failed models.Task
	database.DB.Where("job_id = ?", run.JobId).First(&failed)
	if gap := child.RunAt.Sub(failed.FinishedAt); gap < 5*time.Minute-5*time.Second || gap > 5*time.Minute+5*time.Second {
		t.Fatalf("retry delay must be 5 minutes, got %v", gap)
	}
	if s := summaryOf(t, run.JobId); !eq(stagesOf(s), []string{"scheduled", "waiting"}) || s.Status != "SCHEDULED" || s.Attempts != 1 {
		t.Fatalf("while waiting: stages %v status %s attempts %d", stagesOf(s), s.Status, s.Attempts)
	}

	// 3. five minutes "pass": the run becomes due, and the real scheduler loop queues and publishes it.
	database.DB.Model(&models.Task{}).Where("job_id = ?", child.JobId).Updates(map[string]interface{}{"run_at": time.Now().UTC().Add(-time.Second), "task_type": "prd7_quick_ok"})
	if s := summaryOf(t, run.JobId); !eq(stagesOf(s), []string{"scheduled", "created"}) {
		t.Fatalf("due but not queued: %v", stagesOf(s))
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go worker.StartScheduler(ctx, "prd7-scheduler")
	deadline := time.Now().Add(30 * time.Second)
	for {
		var c models.Task
		database.DB.Where("job_id = ?", child.JobId).First(&c)
		if c.Status == "Queued" && c.PublishedAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the scheduler did not queue and publish the retry run, status %s", c.Status)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if s := summaryOf(t, run.JobId); !eq(stagesOf(s), []string{"scheduled", "queued"}) {
		t.Fatalf("queued: %v", stagesOf(s))
	}
	cancel()

	// 4. worker-12 claims it: attempt 2 succeeds.
	worker.ProcessTask(context.Background(), child.JobId, "worker-12")

	s := summaryOf(t, run.JobId)
	if s.Status != "SUCCEEDED" || s.Attempts != 2 || s.Runs != 2 || s.PreviousFailures != 1 {
		t.Fatalf("headline: %+v", s)
	}
	if len(s.Workers) != 2 || s.Workers[0] != "worker-07" || s.Workers[1] != "worker-12" {
		t.Fatalf("workers %v", s.Workers)
	}
	if !eq(stagesOf(s), []string{"scheduled", "succeeded"}) {
		t.Fatalf("final stages %v", stagesOf(s))
	}
	if s.PIIFindings < 1 {
		t.Fatalf("the email in the payload must show as a finding, got %d", s.PIIFindings)
	}
	if s.FinalAttemptSeconds == nil || s.TotalDurationSeconds == nil || *s.FinalAttemptSeconds < 0 || *s.TotalDurationSeconds < *s.FinalAttemptSeconds {
		t.Fatalf("durations: total %v final %v", s.TotalDurationSeconds, s.FinalAttemptSeconds)
	}
}
