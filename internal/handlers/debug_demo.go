package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/models"
)

// Debug/testing-only endpoints that make three otherwise undemonstrable behaviours visible from the dashboard's debug menu.
// Same ENABLE_DEBUG_ENDPOINTS=true gate and "debug.write" scope as debug_create.go.
//
// Each one exists because the condition it produces cannot be reached by using the system normally:
//
//	rebuild            RebuildRunProjections has no production caller, so the repair tool could not be run at all
//	corrupt projection  a wrong projection only happens through a crash mid-write or a reducer bug
//	duplicate attempt   the duplicate-delivery guard in ProcessTask exists precisely to stop two live attempts
//
// The duplicate one is an injected condition, not a real race: it fabricates the state the detector looks for. Say so when
// demoing it -- claiming it reproduced a real race would be a lie about what the row means.

// --- Rebuild -----------------------------------------------------------------

// PostDebugRebuild runs the run-projection rebuild and returns its report. With ?apply=true it repairs; otherwise it only
// reports, which is the mode worth showing first: it proves the damage exists before anything is written.
func PostDebugRebuild(c *gin.Context) {
	apply := c.Query("apply") == "true"

	report, err := events.RebuildRunProjections(c.Request.Context(), apply)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "rebuild failed partway through"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"applied":  apply,
		"examined": report.Examined,
		"missing":  report.Missing,
		"wrong":    report.Wrong,
		"junk":     report.Junk,
	})
}

// --- Corrupt a projection -----------------------------------------------------

// PostDebugCorruptProjection writes a deliberately wrong current_status onto one run's projection, so a following rebuild
// reports it as Wrong and (with apply) repairs it from the event log.
//
// It writes with Updates rather than Save so only that column changes: the point of the demo is that the projection disagrees
// with its events, not that the row is mangled.
func PostDebugCorruptProjection(c *gin.Context) {
	jobID := c.Param("run_id")

	res := database.DB.WithContext(c.Request.Context()).
		Model(&models.RunProjection{}).
		Where("job_id = ?", jobID).
		Updates(map[string]interface{}{
			"current_status":    "Corrupted",
			"attempt_count":     999,
			"pii_finding_count": 999,
		})

	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not corrupt the projection"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no projection for that run id"})
		return
	}

	c.JSON(http.StatusOK, gin.H{
		"run_id": jobID,
		"note":   "current_status, attempt_count and pii_finding_count are now wrong; run a rebuild to see it reported",
	})
}

// --- Inject a duplicate attempt ------------------------------------------------

// PostDebugDuplicateAttempt inserts a SECOND Claimed attempt for a run, which is the state checkDuplicateExecution looks for
// (two attempts for one job in Claimed or Started). The next monitoring sweep opens a RUN_DUPLICATE_SUSPECTED annotation.
//
// Two things to know when demoing it:
//
//   - inject it onto a run that is already Running or finished. On a run that has not been delivered yet, the real worker's
//     duplicate guard will see this row, treat every delivery as a duplicate, and the run will never execute.
//   - the annotation only resolves once the job is back to at most one live attempt, and this fabricated row never finishes on
//     its own -- delete it with DELETE /debug/attempts/:attempt_id to show the resolve half.
func PostDebugDuplicateAttempt(c *gin.Context) {
	jobID := c.Param("run_id")
	ctx := c.Request.Context()

	var task models.Task
	if err := database.DB.WithContext(ctx).Where("job_id = ?", jobID).First(&task).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "no run with that id"})
		return
	}

	var highest models.Attempt
	database.DB.WithContext(ctx).Where("job_id = ?", jobID).Order("attempt_number DESC").First(&highest)

	attempt := models.Attempt{
		AttemptId:     ulid.Make().String(),
		JobId:         jobID,
		WorkerId:      "debug-injected-worker",
		Status:        "Claimed",
		AttemptNumber: highest.AttemptNumber + 1,
		ClaimedAt:     time.Now().UTC(),
	}

	if err := database.DB.WithContext(ctx).Create(&attempt).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not create the attempt"})
		return
	}

	c.JSON(http.StatusCreated, gin.H{
		"attempt_id":     attempt.AttemptId,
		"run_id":         jobID,
		"attempt_number": attempt.AttemptNumber,
		"note":           "injected, not a real race; the next monitoring sweep should raise RUN_DUPLICATE_SUSPECTED",
	})
}

// DeleteDebugAttempt hard-deletes one attempt by its attempt id, so an injected duplicate can be removed and the annotation
// allowed to resolve. Unscoped for the same reason as the other debug deletes: a soft-deleted row still counts.
func DeleteDebugAttempt(c *gin.Context) {
	attemptID := c.Param("attempt_id")

	res := database.DB.WithContext(c.Request.Context()).Unscoped().Where("attempt_id = ?", attemptID).Delete(&models.Attempt{})
	if res.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "could not delete attempt"})
		return
	}
	if res.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "no attempt with that id"})
		return
	}

	c.JSON(http.StatusOK, gin.H{"attempt_id": attemptID, "deleted": res.RowsAffected})
}
