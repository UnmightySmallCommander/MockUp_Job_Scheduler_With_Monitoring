package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func getJSON(t *testing.T, r *gin.Engine, path string, into interface{}) {
	t.Helper()
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("GET %s: status %d: %s", path, w.Code, w.Body.String())
	}
	if err := json.Unmarshal(w.Body.Bytes(), into); err != nil {
		t.Fatal(err)
	}
}

// Batch 8 (RFC-009 §25): the server says which way a queue is heading; the browser used to work it out from sample history.
func TestGetQueues_CarriesTheServersTrend(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.QueueHealth{}); err != nil {
		t.Fatal(err)
	}
	id := ulid.Make().String()
	growing, shrinking, lone := "b8-up-"+id, "b8-down-"+id, "b8-lone-"+id
	now := time.Now().UTC()
	for i, pending := range []int64{2, 9, 15} { // oldest to newest
		database.DB.Create(&models.QueueHealth{QueueName: growing, PendingCount: pending, SampledAt: now.Add(time.Duration(i-3) * time.Minute)})
	}
	for i, pending := range []int64{30, 12, 4} {
		database.DB.Create(&models.QueueHealth{QueueName: shrinking, PendingCount: pending, SampledAt: now.Add(time.Duration(i-3) * time.Minute)})
	}
	database.DB.Create(&models.QueueHealth{QueueName: lone, PendingCount: 7, SampledAt: now})
	t.Cleanup(func() {
		database.DB.Unscoped().Where("queue_name IN ?", []string{growing, shrinking, lone}).Delete(&models.QueueHealth{})
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/queues", GetQueues)
	var body struct {
		Queues []struct {
			QueueName string
			Trend     string `json:"trend"`
		} `json:"queues"`
	}
	getJSON(t, r, "/queues", &body)
	got := map[string]string{}
	for _, q := range body.Queues {
		got[q.QueueName] = q.Trend
	}
	if got[growing] != "up" || got[shrinking] != "down" || got[lone] != "flat" {
		t.Errorf("trends = up:%q down:%q lone:%q, want up/down/flat", got[growing], got[shrinking], got[lone])
	}
}

func TestQueueTrendAndScheduleSummary_PureRules(t *testing.T) {
	if models.QueueTrend(5, 5, 4) != "flat" || models.QueueTrend(6, 5, 1) != "flat" {
		t.Error("equal counts, or a single sample, are flat")
	}
	late, ontime := 31.0, 30.0
	s := models.SummarizeScheduleRuns([]string{"Completed", "Failed", "Queued", "Completed"}, []*float64{&late, nil, nil, &ontime})
	if s.Total != 4 || s.Ok != 2 || s.Failed != 1 || s.Other != 1 {
		t.Errorf("distribution wrong: %+v", s)
	}
	if s.LateStarts != 1 || s.WorstStartDriftSecond != 31 {
		t.Errorf("exactly 30s is not late, 31s is; a run with no start is never late: %+v", s)
	}
}

// Batch 8 (RFC-009 §25): late starts and the result distribution are counted by the server over a schedule's recent runs.
func TestGetSchedules_CarriesTheRunSummary(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.ScheduleDefinition{}, &models.Task{}, &models.RunProjection{}); err != nil {
		t.Fatal(err)
	}
	sid := "b8-sched-" + ulid.Make().String()
	database.DB.Create(&models.ScheduleDefinition{ScheduleId: sid, TaskName: "b8", TaskType: "noop", IntervalSeconds: 60, Enabled: true, NextRunAt: time.Now().UTC().Add(time.Hour)})
	expected := time.Now().UTC().Add(-time.Hour)
	var jobs []string
	add := func(status string, startAfter time.Duration) {
		job := "b8-run-" + ulid.Make().String()
		jobs = append(jobs, job)
		database.DB.Create(&models.Task{JobId: job, TaskName: "b8", TaskType: "noop", Status: status, ScheduleId: sid, ExpectedAt: expected})
		if startAfter >= 0 {
			database.DB.Create(&models.RunProjection{JobId: job, StartedAt: expected.Add(startAfter)})
		}
	}
	add("Completed", 5*time.Second)  // on time
	add("Completed", 45*time.Second) // late by 45s
	add("Failed", 90*time.Second)    // late by 90s
	add("Queued", -1)                // not started
	t.Cleanup(func() {
		database.DB.Unscoped().Where("schedule_id = ?", sid).Delete(&models.ScheduleDefinition{})
		database.DB.Unscoped().Where("schedule_id = ?", sid).Delete(&models.Task{})
		database.DB.Unscoped().Where("job_id IN ?", jobs).Delete(&models.RunProjection{})
	})

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/schedules", GetSchedules)
	r.GET("/schedules/:schedule_id", GetScheduleDetail)

	var list struct {
		Schedules []struct {
			ScheduleId string
			RunSummary models.ScheduleRunSummary `json:"run_summary"`
		} `json:"schedules"`
	}
	getJSON(t, r, "/schedules?schedule_id="+sid, &list)
	if len(list.Schedules) != 1 {
		t.Fatalf("want the one schedule, got %d", len(list.Schedules))
	}
	got := list.Schedules[0].RunSummary
	want := models.ScheduleRunSummary{Total: 4, Ok: 2, Failed: 1, Other: 1, LateStarts: 2, WorstStartDriftSecond: 90, LateStartThreshold: models.ScheduleLateStartSeconds}
	if got != want {
		t.Errorf("list run_summary = %+v, want %+v", got, want)
	}

	var detail struct {
		RunSummary models.ScheduleRunSummary `json:"run_summary"`
		RecentRuns []interface{}             `json:"recent_runs"`
	}
	getJSON(t, r, "/schedules/"+sid, &detail)
	if detail.RunSummary != want || len(detail.RecentRuns) != 4 {
		t.Errorf("detail must agree with the list and keep its runs: %+v (%d runs)", detail.RunSummary, len(detail.RecentRuns))
	}
}

// Batch 8 (RFC-009 §25): the alert tiles are counted over ALL alerts, not the newest 50 the browser had fetched.
func TestGetAlertSummary_CountsEveryAlert(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.Alert{}); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/alerts/summary", GetAlertSummary)
	var before AlertSummary
	getJSON(t, r, "/alerts/summary", &before)

	tag := "b8-" + ulid.Make().String()
	now := time.Now().UTC()
	mk := func(sev, status string, opened time.Time) {
		database.DB.Create(&models.Alert{AlertID: tag + "-" + ulid.Make().String(), AlertType: "B8_TEST", Severity: sev, Status: status, OpenedAt: opened, SubjectType: "PLATFORM", SubjectID: tag, RuleID: tag})
	}
	mk("CRITICAL", "OPEN", now)
	mk("CRITICAL", "ACKNOWLEDGED", now.Add(-time.Hour))
	mk("WARNING", "OPEN", now.Add(-2*time.Hour))
	mk("WARNING", "RESOLVED", now) // resolved: not active, but still "new"
	for i := 0; i < 60; i++ {      // more than the 50 the browser used to fetch
		mk("INFO", "OPEN", now.Add(-48*time.Hour))
	}
	// a subject with far more active alerts than anything else in the shared test database
	for i := 0; i < 500; i++ {
		database.DB.Create(&models.Alert{AlertID: tag + "-top-" + ulid.Make().String(), AlertType: "B8_TEST", Severity: "INFO", Status: "OPEN", OpenedAt: now.Add(-72 * time.Hour), SubjectType: "QUEUE", SubjectID: tag + "-busiest", RuleID: tag})
	}
	t.Cleanup(func() { database.DB.Unscoped().Where("rule_id = ?", tag).Delete(&models.Alert{}) })

	var after AlertSummary
	getJSON(t, r, "/alerts/summary", &after)
	if d := after.Active - before.Active; d != 563 {
		t.Errorf("active grew by %d, want 563", d)
	}
	if d := after.ActiveBySeverity["INFO"] - before.ActiveBySeverity["INFO"]; d != 560 {
		t.Errorf("INFO grew by %d, want 560 (more than one 50-row page)", d)
	}
	if len(after.TopSubjects) == 0 || after.TopSubjects[0].SubjectID != tag+"-busiest" || after.TopSubjects[0].Active != 500 {
		t.Errorf("the busiest subject must lead the top list: %+v", after.TopSubjects)
	}
	if d := after.ActiveBySeverity["CRITICAL"] - before.ActiveBySeverity["CRITICAL"]; d != 2 {
		t.Errorf("CRITICAL grew by %d, want 2", d)
	}
	if d := after.Acknowledged - before.Acknowledged; d != 1 {
		t.Errorf("acknowledged grew by %d, want 1", d)
	}
	if d := after.New - before.New; d != 2 {
		t.Errorf("new (15 min) grew by %d, want 2", d)
	}
}

func TestGetPIISummary_CountsEveryFindingAndNeverAValue(t *testing.T) {
	if err := database.DB.AutoMigrate(&models.PIIRecord{}); err != nil {
		t.Fatal(err)
	}
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/pii/findings/summary", GetPIISummary)
	var before PIISummary
	getJSON(t, r, "/pii/findings/summary", &before)

	tag := "b8rule-" + ulid.Make().String()
	runA, runB := "b8-run-"+ulid.Make().String(), "b8-run-"+ulid.Make().String()
	mk := func(job, typ, action string) {
		database.DB.Create(&models.PIIRecord{JobID: job, Type: typ, PolicyAction: action, RuleID: tag, FingerprintValue: "SECRET-VALUE-b8"})
	}
	for i := 0; i < 210; i++ { // more than the 200 the browser used to fetch
		mk(runA, "EMAIL", "MASK")
	}
	mk(runB, "SSN", "BLOCK")
	t.Cleanup(func() { database.DB.Unscoped().Where("rule_id = ?", tag).Delete(&models.PIIRecord{}) })

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pii/findings/summary", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status %d", w.Code)
	}
	if contains(w.Body.String(), "SECRET-VALUE-b8") {
		t.Fatal("the summary must never carry a finding's value")
	}
	var after PIISummary
	_ = json.Unmarshal(w.Body.Bytes(), &after)
	if d := after.Total - before.Total; d != 211 {
		t.Errorf("total grew by %d, want 211", d)
	}
	if d := after.ByType["EMAIL"] - before.ByType["EMAIL"]; d != 210 {
		t.Errorf("EMAIL grew by %d, want 210", d)
	}
	if after.ByRule[tag] != 211 || after.ByAction["BLOCK"]-before.ByAction["BLOCK"] != 1 {
		t.Errorf("rule/action counts wrong: rule=%d", after.ByRule[tag])
	}
	if d := after.RunsWithFindings - before.RunsWithFindings; d != 2 {
		t.Errorf("runs with findings grew by %d, want 2", d)
	}
}

func contains(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
