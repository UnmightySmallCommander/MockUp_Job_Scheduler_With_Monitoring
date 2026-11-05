package handlers

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
)

func pi(n int) *int { return &n }

func withRules(t *testing.T, f monitorrules.File) {
	t.Helper()
	prev := monitorrules.Current()
	f.Kind, f.Metadata = "MonitoringRules", monitorrules.Metadata{Name: "test", Version: 3}
	monitorrules.Set(f)
	t.Cleanup(func() { monitorrules.Set(prev) })
}

func TestRunLimitsFor(t *testing.T) {
	withRules(t, monitorrules.File{Spec: monitorrules.Spec{JobTypes: map[string]monitorrules.Settings{
		"report": {ExpectedDurationSeconds: pi(30), WarningAfterSeconds: pi(60), TimeoutSeconds: pi(90)},
	}}})
	now := time.Now().UTC()
	att := func(startedAgo, finishedAgo time.Duration) []models.Attempt {
		a := models.Attempt{StartedAt: now.Add(-startedAgo)}
		if finishedAgo >= 0 {
			a.FinishedAt = now.Add(-finishedAgo)
		}
		return []models.Attempt{a}
	}

	if got := runLimitsFor(models.Task{TaskType: "other", Status: "Running"}, att(time.Hour, -1), now); got != nil {
		t.Errorf("a job type with no limits has no limits object, got %+v", got)
	}
	if got := runLimitsFor(models.Task{TaskType: "report", Status: "Queued"}, nil, now); got == nil || got.Stage != "NOT_STARTED" || got.ElapsedSeconds != nil || got.TimeoutSeconds != 90 {
		t.Errorf("a run that has not started shows its limits and NOT_STARTED, got %+v", got)
	}
	running := runLimitsFor(models.Task{TaskType: "report", Status: "Running"}, att(70*time.Second, -1), now)
	if running == nil || running.Stage != "WARNING" || running.ElapsedSeconds == nil || *running.ElapsedSeconds != 70 {
		t.Errorf("a run 70s in is past its 60s warning, got %+v", running)
	}
	done := runLimitsFor(models.Task{TaskType: "report", Status: "Completed"}, att(300*time.Second, 100*time.Second), now) // ran 200s in total
	if done == nil || done.Stage != "TIMED_OUT" || *done.ElapsedSeconds != 200 {
		t.Errorf("a finished run is judged on its total execution time (200s), got %+v", done)
	}
	// PRD s10.1: the run's own execution_config beats its job type's limits, and the object says so
	own := runLimitsFor(models.Task{TaskType: "report", Status: "Running", ExecutionConfig: &models.ExecutionConfig{TimeoutSeconds: pi(20)}}, att(70*time.Second, -1), now)
	if own == nil || own.TimeoutSeconds != 20 || own.Stage != "TIMED_OUT" || !own.HasRunOverride {
		t.Errorf("a run's own 20s timeout beats the type's 90s (70s in = TIMED_OUT) and is flagged, got %+v", own)
	}
	onlyOwn := runLimitsFor(models.Task{TaskType: "no-limits-type", Status: "Running", ExecutionConfig: &models.ExecutionConfig{TimeoutSeconds: pi(20)}}, att(70*time.Second, -1), now)
	if onlyOwn == nil || onlyOwn.Stage != "TIMED_OUT" {
		t.Errorf("a run can have limits when its job type has none, got %+v", onlyOwn)
	}
	if running.HasRunOverride {
		t.Error("a run with no execution_config is not flagged as overriding")
	}
	quick := runLimitsFor(models.Task{TaskType: "report", Status: "Completed"}, att(300*time.Second, 290*time.Second), now) // 10s
	if quick == nil || quick.Stage != "OK" {
		t.Errorf("a run that finished in 10s is OK, got %+v", quick)
	}
}

func TestGetRuns_CarryTheirLimits(t *testing.T) {
	withRules(t, monitorrules.File{Spec: monitorrules.Spec{JobTypes: map[string]monitorrules.Settings{
		"prd2-report": {ExpectedDurationSeconds: pi(30), TimeoutSeconds: pi(90)},
	}}})
	job := "prd2-" + ulid.Make().String()
	database.DB.Create(&models.Task{JobId: job, TaskName: "x", TaskType: "prd2-report", Status: "Running"})
	database.DB.Create(&models.Attempt{AttemptId: ulid.Make().String(), JobId: job, WorkerId: "w", Status: "Started", StartedAt: time.Now().UTC().Add(-95 * time.Second)})
	t.Cleanup(func() {
		database.DB.Unscoped().Where("job_id = ?", job).Delete(&models.Task{})
		database.DB.Unscoped().Where("job_id = ?", job).Delete(&models.Attempt{})
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/runs", GetTask)
	var out struct {
		Runs []struct {
			Limits *RunLimits `json:"limits"`
		} `json:"runs"`
	}
	getJSON(t, r, "/runs?run_id="+job, &out)
	if len(out.Runs) != 1 || out.Runs[0].Limits == nil {
		t.Fatalf("the run list must carry limits for a job type that has them: %+v", out)
	}
	l := out.Runs[0].Limits
	if l.Stage != "TIMED_OUT" || l.TimeoutSeconds != 90 || l.ExpectedDurationSeconds != 30 {
		t.Errorf("unexpected limits %+v", l)
	}
}

func TestMonitoringRulesRoutes_ReadShowsWhatAppliesAndReloadRejectsABadFile(t *testing.T) {
	prev := monitorrules.Current()
	prevPath := monitoringRulesPath
	t.Cleanup(func() { monitorrules.Set(prev); monitoringRulesPath = prevPath })

	dir := t.TempDir()
	path := filepath.Join(dir, "rules.json")
	monitoringRulesPath = path
	write := func(body string) { os.WriteFile(path, []byte(body), 0o600) }

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/monitoring/rules", GetMonitoringRules)
	r.POST("/monitoring/rules/reload", PostReloadMonitoringRules)
	post := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/monitoring/rules/reload", nil))
		return w
	}

	write(`{"kind":"MonitoringRules","metadata":{"name":"t","version":5},"spec":{"defaults":{"timeout_seconds":600},"job_types":{"report":{"timeout_seconds":1800}}}}`)
	if w := post(); w.Code != http.StatusOK {
		t.Fatalf("a good file must reload: %d %s", w.Code, w.Body.String())
	}
	var view struct {
		Version   int  `json:"version"`
		Enforced  bool `json:"enforced"`
		Effective []struct {
			JobType        string            `json:"job_type"`
			TimeoutSeconds int               `json:"timeout_seconds"`
			Sources        map[string]string `json:"sources"`
		} `json:"effective"`
	}
	getJSON(t, r, "/monitoring/rules", &view)
	if view.Version != 5 || view.Enforced {
		t.Errorf("version %d enforced %v: the file is version 5 and monitoring only", view.Version, view.Enforced)
	}
	if len(view.Effective) != 2 || view.Effective[0].JobType != "" || view.Effective[0].TimeoutSeconds != 600 ||
		view.Effective[1].JobType != "report" || view.Effective[1].TimeoutSeconds != 1800 || view.Effective[1].Sources["timeout_seconds"] != "job_type" {
		t.Errorf("effective rows should be the default then each job type with its source: %+v", view.Effective)
	}

	write(`{"kind":"MonitoringRules","metadata":{"name":"t","version":6},"spec":{"defaults":{"timeout_seconds":-4,"warning_after_seconds":10},"job_types":{}}}`)
	w := post()
	if w.Code != http.StatusBadRequest || !strings.Contains(w.Body.String(), "positive") {
		t.Fatalf("a bad file must be a 400 that says why, got %d %s", w.Code, w.Body.String())
	}
	getJSON(t, r, "/monitoring/rules", &view)
	if view.Version != 5 {
		t.Errorf("a rejected reload must leave version 5 active, got %d", view.Version)
	}
}
