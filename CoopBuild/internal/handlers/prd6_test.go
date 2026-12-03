package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func prd6Router() *gin.Engine {
	r := gin.New()
	r.GET("/runs/:run_id/artifacts", GetRunArtifacts)
	r.GET("/runs/:run_id/attempts", GetRunAttempts)
	r.GET("/components/:instance_id", GetComponent)
	r.GET("/metrics/prometheus", GetPrometheusMetrics)
	return r
}

func prd6Get(t *testing.T, path string) (int, string, http.Header) {
	t.Helper()
	w := httptest.NewRecorder()
	prd6Router().ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	return w.Code, w.Body.String(), w.Header()
}

func prd6Clean(t *testing.T) {
	t.Helper()
	database.DB.AutoMigrate(&models.Task{}, &models.Attempt{}, &models.ExecutionArtifact{}, &models.QueueHealth{}, &models.PIIRecord{}, &models.Worker{}, &models.WorkerHeartbeat{})
	wipe := func() {
		for _, tbl := range []string{"tasks", "attempts", "execution_artifacts", "queue_healths", "pii_records", "workers", "worker_heartbeats"} {
			database.DB.Exec("DELETE FROM " + tbl)
		}
	}
	wipe()
	t.Cleanup(wipe)
}

func prd6Task(status string) models.Task {
	tk := models.Task{JobId: ulid.Make().String(), TaskName: "n", TaskType: "email_digest", Status: status}
	database.DB.Create(&tk)
	return tk
}

func TestRunArtifacts_SanitizedOnlyOrderedFilteredAndScoped(t *testing.T) {
	prd6Clean(t)
	run, other := prd6Task("Completed"), prd6Task("Completed")
	base := time.Now().UTC().Add(-time.Hour)
	mk := func(job, attempt, source, body string, off time.Duration, mod func(*models.ExecutionArtifact)) {
		a := models.ExecutionArtifact{JobID: job, AttemptID: attempt, Source: source, SanitizedBody: body, ScanStatus: "CLEAN", ProducedAt: base.Add(off)}
		if mod != nil {
			mod(&a)
		}
		database.DB.Create(&a)
	}
	mk(run.JobId, "a1", "STRUCTURED_LOG", "second [REDACTED]", 2*time.Minute, func(a *models.ExecutionArtifact) { a.ScanStatus = "TRANSFORMED"; a.FindingCount = 1 })
	mk(run.JobId, "a1", "JOB_RESULT", "first", time.Minute, nil)
	mk(run.JobId, "a2", "ERROR_MESSAGE", "third", 3*time.Minute, nil)
	mk(other.JobId, "x", "JOB_RESULT", "NOT-THIS-RUN", 0, nil)
	// a withheld row must never show text even if one was somehow stored; an expired one shows none either
	mk(run.JobId, "a2", "JOB_RESULT", "LEAKED-BODY", 4*time.Minute, func(a *models.ExecutionArtifact) { a.Withheld = true; a.ScanStatus = "SCAN_ERROR" })
	mk(run.JobId, "a2", "JOB_RESULT", "EXPIRED-BODY", 5*time.Minute, func(a *models.ExecutionArtifact) { a.BodyExpired = true })

	code, body, _ := prd6Get(t, "/runs/"+run.JobId+"/artifacts")
	if code != 200 {
		t.Fatalf("%d %s", code, body)
	}
	if strings.Contains(body, "NOT-THIS-RUN") || strings.Contains(body, "LEAKED-BODY") || strings.Contains(body, "EXPIRED-BODY") {
		t.Fatalf("a body that must not be shown was returned: %s", body)
	}
	var got struct {
		Artifacts []ArtifactView `json:"artifacts"`
		Count     int            `json:"count"`
	}
	json.Unmarshal([]byte(body), &got)
	if got.Count != 5 || got.Artifacts[0].SanitizedBody != "first" || got.Artifacts[1].SanitizedBody != "second [REDACTED]" || got.Artifacts[2].SanitizedBody != "third" {
		t.Fatalf("order or content wrong: %+v", got.Artifacts)
	}
	if got.Artifacts[1].ScanStatus != "TRANSFORMED" || got.Artifacts[1].FindingCount != 1 {
		t.Fatalf("scan facts missing: %+v", got.Artifacts[1])
	}
	if !got.Artifacts[3].Withheld || got.Artifacts[3].SanitizedBody != "" || !got.Artifacts[4].BodyExpired {
		t.Fatalf("withheld/expired flags wrong: %+v", got.Artifacts[3:])
	}

	_, body, _ = prd6Get(t, "/runs/"+run.JobId+"/artifacts?source=ERROR_MESSAGE")
	json.Unmarshal([]byte(body), &got)
	if got.Count != 1 || got.Artifacts[0].SanitizedBody != "third" {
		t.Fatalf("source filter: %s", body)
	}
	_, body, _ = prd6Get(t, "/runs/"+run.JobId+"/artifacts?attempt_id=a1")
	json.Unmarshal([]byte(body), &got)
	if got.Count != 2 {
		t.Fatalf("attempt filter: %s", body)
	}
	if code, _, _ := prd6Get(t, "/runs/nope/artifacts"); code != 404 {
		t.Fatalf("unknown run: %d", code)
	}
}

func TestRunAttempts_OrderedWithNullTimesAndUnknownRun404(t *testing.T) {
	prd6Clean(t)
	run := prd6Task("Failed")
	now := time.Now().UTC()
	database.DB.Create(&models.Attempt{AttemptId: "att1", JobId: run.JobId, WorkerId: "w", Status: "Failed", AttemptNumber: 1, ClaimedAt: now, StartedAt: now, FinishedAt: now, FailureCategory: "TIMEOUT", ErrorCode: "SLOW"})
	database.DB.Create(&models.Attempt{AttemptId: "att2", JobId: run.JobId, WorkerId: "w", Status: "Claimed", AttemptNumber: 2, ClaimedAt: now})
	_, body, _ := prd6Get(t, "/runs/"+run.JobId+"/attempts")
	var got struct {
		Attempts []AttemptView `json:"attempts"`
	}
	json.Unmarshal([]byte(body), &got)
	if len(got.Attempts) != 2 || got.Attempts[0].AttemptID != "att1" || got.Attempts[1].AttemptID != "att2" {
		t.Fatalf("order: %s", body)
	}
	if got.Attempts[0].ErrorCode != "SLOW" || got.Attempts[0].StartedAt == nil {
		t.Fatalf("fields: %+v", got.Attempts[0])
	}
	if got.Attempts[1].StartedAt != nil || got.Attempts[1].FinishedAt != nil {
		t.Fatalf("an attempt that has not started must show null times, got %+v", got.Attempts[1])
	}
	if code, _, _ := prd6Get(t, "/runs/nope/attempts"); code != 404 {
		t.Fatalf("unknown run: %d", code)
	}
}

func TestComponentDetail_FoundAndUnknown(t *testing.T) {
	prd6Clean(t)
	w := seedWorker("w-detail", models.Worker{ComponentType: "Worker"}, time.Second)
	code, body, _ := prd6Get(t, "/components/"+w.InstanceId)
	if code != 200 || !strings.Contains(body, w.InstanceId) || !strings.Contains(body, `"health":"HEALTHY"`) {
		t.Fatalf("%d %s", code, body)
	}
	if code, _, _ := prd6Get(t, "/components/does-not-exist"); code != 404 {
		t.Fatalf("unknown component: %d", code)
	}
}

func TestPrometheus_CountersLatenciesQueuesAndNoHighCardinalityLabels(t *testing.T) {
	prd6Clean(t)
	now := time.Now().UTC()
	pub := now.Add(-30 * time.Second)
	run := models.Task{JobId: "RUNID-MUST-NOT-APPEAR", TaskName: "n", TaskType: "SECRET-JOBTYPE", Status: "Completed", PublishedAt: &pub, ExpectedAt: now.Add(-40 * time.Second), FinishedAt: now}
	database.DB.Create(&run)
	database.DB.Create(&models.Task{JobId: "retry1", TaskName: "n", TaskType: "t", Status: "Failed", ParentRunId: run.JobId, FinishedAt: now})
	// a re-run someone asked for (source_run_id set) is not an automatic retry
	database.DB.Create(&models.Task{JobId: "rerun1", TaskName: "n", TaskType: "t", Status: "Completed", ParentRunId: run.JobId, SourceRunId: run.JobId, FinishedAt: now})
	database.DB.Create(&models.Attempt{AttemptId: "ATTEMPT-MUST-NOT-APPEAR", JobId: run.JobId, WorkerId: "w1", Status: "Succeeded", AttemptNumber: 1,
		ClaimedAt: now.Add(-20 * time.Second), StartedAt: now.Add(-10 * time.Second), FinishedAt: now})
	// a second attempt of the same run: drift is the FIRST start only, so this later start must not count
	database.DB.Create(&models.Attempt{AttemptId: "att-second", JobId: run.JobId, WorkerId: "w1", Status: "Succeeded", AttemptNumber: 2,
		ClaimedAt: now.Add(-5 * time.Second), StartedAt: now.Add(-4 * time.Second), FinishedAt: now})
	database.DB.Create(&models.QueueHealth{QueueName: "q-old", StreamLength: 1, SampledAt: now.Add(-time.Hour)})
	database.DB.Create(&models.QueueHealth{QueueName: "q-old", StreamLength: 7, OldestPendingAgeSeconds: 12, ConsumerCount: 3, ThroughputPerMinute: 4.5, SampledAt: now})
	database.DB.Create(&models.PIIRecord{JobID: run.JobId, Type: "EMAIL", PolicyAction: "REDACT"})

	code, body, hdr := prd6Get(t, "/metrics/prometheus")
	if code != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/plain") {
		t.Fatalf("%d %v", code, hdr)
	}
	for _, want := range []string{
		"\njobs_created_total 3\n", "\njobs_completed_total 2\n", "\njobs_failed_total 1\n", "\njobs_retried_total 1\n", "\njobs_started_total 2\n",
		`job_queue_latency_seconds{quantile="0.5"} 10`, `job_execution_duration_seconds{quantile="0.95"} 10`, `job_schedule_drift_seconds{quantile="0.5"} 30`, `job_schedule_drift_seconds{quantile="0.99"} 30`,
		`queue_depth{queue="q-old"} 7`, `queue_oldest_message_age_seconds{queue="q-old"} 12`, `queue_consumer_count{queue="q-old"} 3`,
		`queue_processing_rate_per_minute{queue="q-old"} 4.5`, `pii_findings_total{action="REDACT",pii_type="EMAIL"} 1`,
		"\npii_scan_errors_total 0\n", "\nrealtime_connections ", "# TYPE jobs_created_total counter",
	} {
		if !strings.Contains("\n"+body, want) {
			t.Errorf("missing %q in:\n%s", want, body)
		}
	}
	// cardinality guard: no run/attempt id and no job type may reach a label or a value
	for _, bad := range []string{"RUNID-MUST-NOT-APPEAR", "ATTEMPT-MUST-NOT-APPEAR", "SECRET-JOBTYPE", "run_id=", "attempt_id=", "job_type="} {
		if strings.Contains(body, bad) {
			t.Errorf("high-cardinality value %q leaked into the metrics", bad)
		}
	}
	if strings.Contains(body, `queue_depth{queue="q-old"} 1`) {
		t.Error("an older queue sample was used")
	}
}

func TestPrometheus_NoSamplesMeansNoLatencySeriesNotZero(t *testing.T) {
	prd6Clean(t)
	_, body, _ := prd6Get(t, "/metrics/prometheus")
	if strings.Contains(body, "job_queue_latency_seconds") || strings.Contains(body, "job_execution_duration_seconds") {
		t.Fatalf("latency series with no samples must be omitted:\n%s", body)
	}
	if !strings.Contains(body, "\njobs_created_total 0\n") {
		t.Fatalf("counters are reported as 0:\n%s", body)
	}
}
