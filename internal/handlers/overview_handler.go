package handlers

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/freshness"
	"MTL_Scheduler_PII_Test/internal/models"
)

// RFC-010 §16: "A safe live view should establish a snapshot before applying
// incremental updates." This IS that snapshot -- deliberately minimal today
// (a handful of real counts, not the full §22 Live Platform Overview list),
// proving the snapshot-then-subscribe contract works end to end before
// building out every field §22 eventually wants.
//
// THE CALLING CONTRACT THAT CLOSES THE "BLIND WINDOW" (§16):
//  1. Client calls GET /overview
//  2. Client stores the returned live.watermark BEFORE doing anything else
//  3. Client opens CONNECT /live?after=<that watermark>  (once §17+ exist)
//
// A change that happens between steps 1 and 3 is NOT missed, because the
// watermark was read from the database at step 1, and the live connection in
// step 3 asks for "everything after" that exact point -- not "everything
// from now." Getting this ORDER right is the entire point of §16; the
// watermark value itself was already solved by CurrentWatermark's safety
// margin (§10).
type OverviewResponse struct {
	ActiveRuns     int64 `json:"active_runs"`
	QueuedRuns     int64 `json:"queued_runs"`
	OpenAlerts     int64 `json:"open_alerts"`
	DegradedQueues int64 `json:"degraded_queues"`
	OfflineWorkers int64 `json:"offline_workers"`
	// RetryingChains is how many execution chains have a retry run in flight right now (RFC-010 §22 "Retrying chains"): a run created by a
	// retry (it has a parent) that is Pending, Queued or Running.
	RetryingChains int64 `json:"retrying_chains"`

	Freshness freshness.FreshnessInfo `json:"freshness"`
	Live      freshness.LiveInfo      `json:"live"`
}

func GetOverview(c *gin.Context) {
	ctx := c.Request.Context()

	var activeRuns, queuedRuns, openAlerts, degradedQueues, retryingChains int64

	database.DB.WithContext(ctx).Model(&models.Task{}).
		Where("status = ?", "Running").Count(&activeRuns)

	database.DB.WithContext(ctx).Model(&models.Task{}).
		Where("status = ?", "Pending").Count(&queuedRuns)

	database.DB.WithContext(ctx).Model(&models.Task{}).
		Where("parent_run_id <> '' AND status IN ?", []string{"Pending", "Queued", "Running"}).
		Distinct("execution_chain_id").Count(&retryingChains)

	database.DB.WithContext(ctx).Model(&models.Alert{}).
		Where("status = ?", "OPEN").Count(&openAlerts)

	// the NEWEST sample of each queue, judged by the one verdict function (it used to count every old sample over the threshold)
	var newestSamples []models.QueueHealth
	database.DB.WithContext(ctx).Raw("SELECT DISTINCT ON (queue_name) * FROM queue_healths WHERE deleted_at IS NULL ORDER BY queue_name, sampled_at DESC").Scan(&newestSamples)
	for _, sample := range newestSamples {
		if health, _ := models.QueueVerdict(sample); health == "DEGRADED" {
			degradedQueues++
		}
	}

	// Offline workers: reduce to newest-per-WorkerId first, same as
	// GetWorkers, then count by heartbeat age -- doing this inline rather
	// than calling GetWorkers to avoid coupling two handlers together for
	// one number.
	var workers []models.Worker
	database.DB.WithContext(ctx).Order("started_at DESC").Find(&workers)
	seenWorker := make(map[string]bool)
	var offlineWorkers int64
	for _, w := range workers {
		if seenWorker[w.WorkerId] {
			continue
		}
		seenWorker[w.WorkerId] = true

		var hb models.WorkerHeartbeat
		err := database.DB.WithContext(ctx).
			Where("worker_id = ?", w.WorkerId).
			Order("occurred_at DESC").Limit(1).First(&hb).Error
		if err != nil {
			offlineWorkers++ // no heartbeat at all -- treat as offline
			continue
		}
		// PRD s15: the same verdict (and the same configurable thresholds) as GET /workers. This used to test only for a zero timestamp, so a
		// worker silent for hours was never counted offline here.
		verdict, _ := models.InstanceHealth(models.ComponentInstance{LastSeenAt: hb.OccurredAt}, time.Now().UTC(), models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter)
		if hb.OccurredAt.IsZero() || verdict == "OFFLINE" {
			offlineWorkers++
		}
	}

	watermark, _ := freshness.CurrentWatermark(ctx)

	var newestEvent models.EventEnvelope
	database.DB.WithContext(ctx).Order("occurred_at DESC").Limit(1).First(&newestEvent)

	c.JSON(http.StatusOK, OverviewResponse{
		ActiveRuns:     activeRuns,
		QueuedRuns:     queuedRuns,
		OpenAlerts:     openAlerts,
		DegradedQueues: degradedQueues,
		OfflineWorkers: offlineWorkers,
		RetryingChains: retryingChains,

		Freshness: freshness.FreshnessFrom(newestEvent.OccurredAt),
		Live:      freshness.LiveInfo{Watermark: watermark},
	})
}
