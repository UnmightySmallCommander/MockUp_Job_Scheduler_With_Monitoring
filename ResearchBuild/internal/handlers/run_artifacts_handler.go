package handlers

import (
	"errors"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/health"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/taskservice"
)

// PRD s41 / s58: the run detail's logs and attempts. Only the SANITIZED body of an artifact is ever returned here (the raw value stays behind
// the admin vault route), and an artifact whose scan could not be trusted comes back with no body and withheld=true.

// maxArtifactsPerResponse bounds one response; a run has a handful of artifacts, so reaching it means something is wrong.
const maxArtifactsPerResponse = 200

// ArtifactView is one stored artifact as the API shows it.
type ArtifactView struct {
	ArtifactID    uint      `json:"artifact_id"`
	AttemptID     string    `json:"attempt_id"`
	Source        string    `json:"source"`
	SanitizedBody string    `json:"sanitized_body"`
	Truncated     bool      `json:"truncated"`
	OriginalBytes int       `json:"original_bytes"`
	Withheld      bool      `json:"withheld"`
	BodyExpired   bool      `json:"body_expired"`
	ScanStatus    string    `json:"scan_status"`
	FindingCount  int       `json:"finding_count"`
	PolicyName    string    `json:"policy_name"`
	PolicyVersion int       `json:"policy_version"`
	ProducedAt    time.Time `json:"produced_at"`
}

// AttemptView is one attempt of a run.
type AttemptView struct {
	AttemptID       string     `json:"attempt_id"`
	AttemptNumber   int        `json:"attempt_number"`
	WorkerID        string     `json:"worker_id"`
	Status          string     `json:"status"`
	ClaimedAt       *time.Time `json:"claimed_at"`
	StartedAt       *time.Time `json:"started_at"`
	FinishedAt      *time.Time `json:"finished_at"`
	FailureCategory string     `json:"failure_category"`
	ErrorCode       string     `json:"error_code"`
}

func timePtr(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}

func runExists(c *gin.Context, runID string) bool {
	var n int64
	if err := database.DB.WithContext(c.Request.Context()).Model(&models.Task{}).Where("job_id = ?", runID).Count(&n).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to look up the run"})
		return false
	}
	if n == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "run not found"})
		return false
	}
	return true
}

// GetRunArtifacts serves GET /runs/:run_id/artifacts?source=&attempt_id=
func GetRunArtifacts(c *gin.Context) {
	runID := c.Param("run_id")
	if !runExists(c, runID) {
		return
	}
	q := database.DB.WithContext(c.Request.Context()).Where("job_id = ?", runID)
	if v := c.Query("source"); v != "" {
		q = q.Where("source = ?", v)
	}
	if v := c.Query("attempt_id"); v != "" {
		q = q.Where("attempt_id = ?", v)
	}
	var rows []models.ExecutionArtifact
	if err := q.Order("produced_at ASC, id ASC").Limit(maxArtifactsPerResponse).Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load artifacts"})
		return
	}
	out := make([]ArtifactView, 0, len(rows))
	for _, a := range rows {
		body := a.SanitizedBody
		if a.Withheld || a.BodyExpired {
			body = "" // belt and braces: a withheld row never carries a body, and an expired one has been blanked
		}
		out = append(out, ArtifactView{
			ArtifactID: a.ID, AttemptID: a.AttemptID, Source: a.Source, SanitizedBody: body, Truncated: a.Truncated,
			OriginalBytes: a.OriginalBytes, Withheld: a.Withheld, BodyExpired: a.BodyExpired, ScanStatus: a.ScanStatus,
			FindingCount: a.FindingCount, PolicyName: a.PolicyName, PolicyVersion: a.PolicyVersion, ProducedAt: a.ProducedAt,
		})
	}
	c.JSON(http.StatusOK, gin.H{"run_id": runID, "artifacts": out, "count": len(out)})
}

// GetRunAttempts serves GET /runs/:run_id/attempts
func GetRunAttempts(c *gin.Context) {
	runID := c.Param("run_id")
	if !runExists(c, runID) {
		return
	}
	var rows []models.Attempt
	if err := database.DB.WithContext(c.Request.Context()).Where("job_id = ?", runID).Order("attempt_number ASC, id ASC").Find(&rows).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load attempts"})
		return
	}
	out := make([]AttemptView, 0, len(rows))
	for _, a := range rows {
		out = append(out, AttemptView{
			AttemptID: a.AttemptId, AttemptNumber: a.AttemptNumber, WorkerID: a.WorkerId, Status: a.Status,
			ClaimedAt: timePtr(a.ClaimedAt), StartedAt: timePtr(a.StartedAt), FinishedAt: timePtr(a.FinishedAt),
			FailureCategory: a.FailureCategory, ErrorCode: a.ErrorCode,
		})
	}
	c.JSON(http.StatusOK, gin.H{"run_id": runID, "attempts": out, "count": len(out)})
}

// GetComponent serves GET /components/:instance_id: one component instance's health, from the same projection as GET /components.
func GetComponent(c *gin.Context) {
	report, err := health.Build(c.Request.Context())
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to build the component health report"})
		return
	}
	id := c.Param("instance_id")
	for _, comp := range report.Components {
		if comp.InstanceID == id {
			c.JSON(http.StatusOK, comp)
			return
		}
	}
	c.JSON(http.StatusNotFound, gin.H{"error": "component not found"})
}

// PostCancelRun serves POST /runs/:run_id/cancel (PRD 7). 200 with the run when it was cancelled, 404 for an unknown run, 409 when it
// cannot be cancelled (running, finished, or already cancelled).
func PostCancelRun(c *gin.Context) {
	task, err := taskservice.CancelRun(c.Request.Context(), c.Param("run_id"))
	switch {
	case err == nil:
		c.JSON(http.StatusOK, gin.H{"run_id": task.JobId, "status": task.Status, "rfc_state": models.RFCState(task.Status, "", task.RetryIndex)})
	case errors.Is(err, taskservice.ErrRunNotFound):
		c.JSON(http.StatusNotFound, gin.H{"error": "run not found"})
	case errors.Is(err, taskservice.ErrRunRunning), errors.Is(err, taskservice.ErrRunFinished), errors.Is(err, taskservice.ErrRunAlreadyAbort):
		c.JSON(http.StatusConflict, gin.H{"error": err.Error(), "status": task.Status})
	default:
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to cancel the run"})
	}
}

// GetRunSummary serves GET /runs/:run_id/summary (PRD s60): the chain the run belongs to, summarised, with each run's retry stage.
func GetRunSummary(c *gin.Context) {
	ctx := c.Request.Context()
	var task models.Task
	if err := database.DB.WithContext(ctx).Where("job_id = ?", c.Param("run_id")).First(&task).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "run not found"})
		return
	}
	var tasks []models.Task
	if err := database.DB.WithContext(ctx).Where("execution_chain_id = ?", task.ExecutionChainId).Find(&tasks).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to load the chain"})
		return
	}
	ids := make([]string, 0, len(tasks))
	for _, t := range tasks {
		ids = append(ids, t.JobId)
	}
	var attempts []models.Attempt
	database.DB.WithContext(ctx).Where("job_id IN ?", ids).Find(&attempts)
	var pii int64
	database.DB.WithContext(ctx).Model(&models.PIIRecord{}).Where("job_id IN ?", ids).Count(&pii)
	c.JSON(http.StatusOK, gin.H{"run_id": task.JobId, "execution_chain_id": task.ExecutionChainId, "summary": models.SummarizeChain(tasks, attempts, int(pii), time.Now().UTC())})
}
