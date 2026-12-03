package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// Debug/testing-only endpoints for the dashboard's debug menu: a straight-to-DB insert of a ScheduleDefinition or an Alert, for
// demoing screens that would otherwise need the real pipeline (a worker firing a schedule, a monitoring sweep opening an alert)
// to ever show anything. Registered ONLY under the same ENABLE_DEBUG_ENDPOINTS=true gate as ResetAllData (see
// routes.SetupRouter) and behind their own "debug.write" scope.
//
// Creating a task does NOT need a debug endpoint: POST /tasks (handlers.CreateTask) already exists, is not debug-gated, and is
// the real pipeline (PII scan, execution chain, publish to Redis) — the debug menu's "New Task" tab calls that directly.

// --- Schedule --------------------------------------------------------------

// debugScheduleRequest is deliberately looser than taskservice's validation: this path skips PII scanning, queue validation,
// and monitor-rule checks entirely, because a demo schedule is not going to run through the pipeline that would need them.
type debugScheduleRequest struct {
	TaskName        string `json:"task_name" binding:"required"`
	TaskType        string `json:"task_type" binding:"required"`
	Payload         string `json:"payload"`
	IntervalSeconds int    `json:"interval_seconds" binding:"required"`
	Enabled         *bool  `json:"enabled"`      // omitted/null -> true
	NextRunAt       string `json:"next_run_at"` // RFC3339; omitted/empty -> now (due immediately, the usual demo case)
}

// PostDebugCreateSchedule inserts a ScheduleDefinition row directly. There is currently no production path to create a
// schedule at all (see internal/worker/scheduler.go's fireRecurringSchedules, which only ever reads existing rows) — only
// this debug path and test code write one.
func PostDebugCreateSchedule(c *gin.Context) {
	var req debugScheduleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	nextRunAt := time.Now()
	if req.NextRunAt != "" {
		t, err := time.Parse(time.RFC3339, req.NextRunAt)
		if err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "next_run_at must be RFC3339, e.g. 2026-10-16T15:00:00Z"})
			return
		}
		nextRunAt = t
	}

	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}

	sched := models.ScheduleDefinition{
		ScheduleId:      ulid.Make().String(),
		TaskName:        req.TaskName,
		TaskType:        req.TaskType,
		Payload:         req.Payload,
		IntervalSeconds: req.IntervalSeconds,
		NextRunAt:       nextRunAt,
		Enabled:         enabled,
	}

	if err := database.DB.WithContext(c.Request.Context()).Create(&sched).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create schedule"})
		return
	}

	c.JSON(http.StatusCreated, sched)
}

// --- Alert ------------------------------------------------------------------

type debugAlertRequest struct {
	AlertType   string `json:"alert_type" binding:"required"` // RFC-007 §4 vocabulary: RUN_STUCK, QUEUE_BACKLOG, PII_DETECTED, ...
	Severity    string `json:"severity" binding:"required"`   // INFO | WARNING | CRITICAL
	SubjectType string `json:"subject_type" binding:"required"`
	SubjectID   string `json:"subject_id" binding:"required"`
	Summary     string `json:"summary" binding:"required"`
	Evidence    string `json:"evidence"` // free-form JSON text; stored as-is, no shape enforced
	RuleID      string `json:"rule_id"`
}

// PostDebugCreateAlert inserts an Alert row directly, OPEN, with no SourceAnnotationID. This is a fabricated end-state row for
// UI demos, not evidence of a real condition: it bypasses rule matching (internal/alerting/rule_matching.go) and the
// MonitoringAnnotation that would normally cause an alert entirely, so — unlike a real monitoring-sourced alert — it is never
// auto-resolved when some underlying condition clears. Acknowledge/resolve it by hand from the Alerts screen.
func PostDebugCreateAlert(c *gin.Context) {
	var req debugAlertRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	if req.Evidence == "" {
		req.Evidence = "{}"
	}
	if req.RuleID == "" {
		req.RuleID = "debug-menu"
	}

	alert := models.Alert{
		AlertID:     ulid.Make().String(),
		AlertType:   req.AlertType,
		Severity:    req.Severity,
		Status:      "OPEN",
		OpenedAt:    time.Now(),
		SubjectType: req.SubjectType,
		SubjectID:   req.SubjectID,
		RuleID:      req.RuleID,
		RuleVersion: 1,
		Evidence:    req.Evidence,
		Summary:     req.Summary,
	}

	if err := database.DB.WithContext(c.Request.Context()).Create(&alert).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create alert"})
		return
	}

	c.JSON(http.StatusCreated, alert)
}

// --- Deletes -----------------------------------------------------------------
//
// All three are HARD deletes (Unscoped). The models embed gorm.Model, so an ordinary Delete would only set deleted_at and the row
// would linger invisibly — which is the opposite of what a demo cleanup wants. Same effect as the DELETE ... FROM statements you
// would otherwise run by hand in psql.

// DeleteDebugTask removes one run by its job id. It does NOT touch the run's attempts, events or PII findings: those are keyed by
// job id and simply stop being reachable, exactly as they would after a manual DELETE.
func DeleteDebugTask(c *gin.Context) {
	jobID := c.Param("run_id")

	res := database.DB.WithContext(c.Request.Context()).Unscoped().Where("job_id = ?", jobID).Delete(&models.Task{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete run"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no run with that id"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"run_id": jobID, "deleted": res.RowsAffected})
}

// DeleteDebugSchedule removes a ScheduleDefinition. With ?with_runs=true it also removes every task that schedule fired (the runs
// carrying its schedule_id), which is the usual demo cleanup: turning a schedule off stops new runs, but the ones it already
// created stay in the Runs list until something deletes them.
func DeleteDebugSchedule(c *gin.Context) {
	scheduleID := c.Param("schedule_id")
	ctx := c.Request.Context()

	var deletedRuns int64
	if c.Query("with_runs") == "true" {
		res := database.DB.WithContext(ctx).Unscoped().Where("schedule_id = ?", scheduleID).Delete(&models.Task{})
		if res.Error != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete the schedule's runs"})
			return
		}
		deletedRuns = res.RowsAffected
	}

	res := database.DB.WithContext(ctx).Unscoped().Where("schedule_id = ?", scheduleID).Delete(&models.ScheduleDefinition{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete schedule"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no schedule with that id"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"schedule_id": scheduleID, "deleted_runs": deletedRuns})
}

// DeleteDebugAlert removes one alert by its alert id.
func DeleteDebugAlert(c *gin.Context) {
	alertID := c.Param("alert_id")

	res := database.DB.WithContext(c.Request.Context()).Unscoped().Where("alert_id = ?", alertID).Delete(&models.Alert{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete alert"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no alert with that id"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"alert_id": alertID, "deleted": res.RowsAffected})
}
