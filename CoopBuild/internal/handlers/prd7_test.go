package handlers

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func prd7Do(t *testing.T, method, path string) (int, string) {
	t.Helper()
	r := gin.New()
	r.POST("/runs/:run_id/cancel", PostCancelRun)
	r.GET("/runs/:run_id/summary", GetRunSummary)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(method, path, nil))
	return w.Code, w.Body.String()
}

func TestPostCancelRun_200ForPendingAnd409ForTheRest(t *testing.T) {
	prd6Clean(t)
	for status, want := range map[string]int{"Pending": 200, "Queued": 200, "Running": 409, "Completed": 409, "Failed": 409, "Cancelled": 409} {
		tk := prd6Task(status)
		code, body := prd7Do(t, "POST", "/runs/"+tk.JobId+"/cancel")
		if code != want {
			t.Errorf("%s: %d want %d (%s)", status, code, want, body)
		}
		if want == 200 {
			var got struct{ Status, RFCState string }
			json.Unmarshal([]byte(body), &got)
			if got.Status != "Cancelled" {
				t.Errorf("%s: body %s", status, body)
			}
		}
	}
	if code, _ := prd7Do(t, "POST", "/runs/does-not-exist/cancel"); code != 404 {
		t.Errorf("unknown run: %d", code)
	}
}

func TestPostCancelRun_RunningRunIsNotTouchedAndTheMessageSaysWhy(t *testing.T) {
	prd6Clean(t)
	tk := prd6Task("Running")
	_, body := prd7Do(t, "POST", "/runs/"+tk.JobId+"/cancel")
	var got struct{ Error, Status string }
	json.Unmarshal([]byte(body), &got)
	if got.Status != "Running" || !strings.Contains(got.Error, "running") {
		t.Fatalf("%s", body)
	}
	var after models.Task
	database.DB.Where("job_id = ?", tk.JobId).First(&after)
	if after.Status != "Running" {
		t.Fatalf("a running run must stay Running, got %s", after.Status)
	}
}

func TestGetRunSummary_ChainOfTwoRuns(t *testing.T) {
	prd6Clean(t)
	chain := ulid.Make().String()
	base := time.Now().UTC().Add(-10 * time.Minute)
	r1 := models.Task{JobId: "s-run1", TaskName: "n", TaskType: "t", Status: "Failed", ExecutionChainId: chain, FinishedAt: base.Add(45 * time.Second)}
	database.DB.Create(&r1)
	r2 := models.Task{JobId: "s-run2", TaskName: "n", TaskType: "t", Status: "Completed", ExecutionChainId: chain, RetryIndex: 1, ParentRunId: "s-run1", FinishedAt: base.Add(373 * time.Second)}
	database.DB.Create(&r2)
	database.DB.Model(&models.Task{}).Where("job_id = ?", "s-run1").Update("created_at", base)
	database.DB.Model(&models.Task{}).Where("job_id = ?", "s-run2").Update("created_at", base.Add(45*time.Second))
	database.DB.Create(&models.Attempt{AttemptId: "a1", JobId: "s-run1", WorkerId: "worker-07", Status: "Failed", ClaimedAt: base.Add(time.Second), StartedAt: base.Add(time.Second), FinishedAt: base.Add(45 * time.Second)})
	database.DB.Create(&models.Attempt{AttemptId: "a2", JobId: "s-run2", WorkerId: "worker-12", Status: "Succeeded", ClaimedAt: base.Add(346 * time.Second), StartedAt: base.Add(346 * time.Second), FinishedAt: base.Add(373 * time.Second)})
	database.DB.Create(&models.PIIRecord{JobID: "s-run1", Type: "EMAIL", PolicyAction: "REDACT"})
	database.DB.Create(&models.PIIRecord{JobID: "s-run2", Type: "EMAIL", PolicyAction: "REDACT"})

	for _, id := range []string{"s-run1", "s-run2"} { // either run of the chain gives the same summary
		code, body := prd7Do(t, "GET", "/runs/"+id+"/summary")
		if code != 200 {
			t.Fatalf("%d %s", code, body)
		}
		var got struct {
			Summary models.ChainSummary `json:"summary"`
		}
		json.Unmarshal([]byte(body), &got)
		s := got.Summary
		if s.Status != "SUCCEEDED" || s.Attempts != 2 || s.PIIFindings != 2 || len(s.Workers) != 2 || s.Workers[0] != "worker-07" ||
			s.TotalDurationSeconds == nil || int(*s.TotalDurationSeconds) != 373 || s.FinalAttemptSeconds == nil || int(*s.FinalAttemptSeconds) != 27 {
			t.Fatalf("%s: %s", id, body)
		}
	}
	if code, _ := prd7Do(t, "GET", "/runs/nope/summary"); code != 404 {
		t.Fatalf("unknown run: %d", code)
	}
}

func TestRunListItem_RetryStageUsesWhetherARetryRunExists(t *testing.T) {
	prd6Clean(t)
	parent := models.Task{JobId: "rs-parent", TaskName: "n", TaskType: "t", Status: "Failed", ExecutionChainId: "rs"}
	child := models.Task{JobId: "rs-child", TaskName: "n", TaskType: "t", Status: "Pending", ExecutionChainId: "rs", RetryIndex: 1, ParentRunId: "rs-parent", RunAt: time.Now().UTC().Add(time.Hour)}
	rerun := models.Task{JobId: "rs-rerun", TaskName: "n", TaskType: "t", Status: "Completed", ParentRunId: "rs-parent", SourceRunId: "rs-parent"}
	database.DB.Create(&parent)
	database.DB.Create(&child)
	database.DB.Create(&rerun)
	has := retryChildrenOf(t.Context(), []string{"rs-parent", "rs-child", "rs-rerun"})
	if !has["rs-parent"] || has["rs-child"] {
		t.Fatalf("retry children %v", has)
	}
	now := time.Now().UTC()
	p, c := RunListItem{Task: parent}, RunListItem{Task: child}
	p.setRetryStage(has["rs-parent"], now)
	c.setRetryStage(has["rs-child"], now)
	if p.RetryStage != "scheduled" || c.RetryStage != "waiting" {
		t.Fatalf("parent %q child %q", p.RetryStage, c.RetryStage)
	}
	// a rerun (source_run_id set) is not a retry: it must not make the parent "scheduled" on its own
	database.DB.Unscoped().Where("job_id = ?", "rs-child").Delete(&models.Task{})
	if retryChildrenOf(t.Context(), []string{"rs-parent"})["rs-parent"] {
		t.Fatal("a rerun must not count as a retry run")
	}
}
