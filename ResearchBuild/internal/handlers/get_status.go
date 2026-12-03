package handlers

import (
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/freshness"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pagination"
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type WorkerListItem struct {
	WorkerId           string
	InstanceId         string
	Hostname           string
	StartedAt          time.Time
	ConfiguredCapacity int
	LastHeartbeat      time.Time
	RunningAttempts    int
	Capacity           int

	// RFC-005 §7 Worker Projection. Additive; snake_case like the newer structs.
	Health        string `json:"health"`        // HEALTHY | DEGRADED | OFFLINE | UNKNOWN
	HealthReason  string `json:"health_reason"` // the numbers behind it
	BuildRevision string `json:"build_revision"`

	// PRD s14 / s42, all worked out by the server.
	ComponentType string   `json:"component_type"`
	ProcessID     int      `json:"process_id"`               // the OS process; 0 for an instance registered before this was recorded
	Queues        []string `json:"queues"`                   // what it consumes; empty for a scheduler or reclaimer
	UptimeSeconds int64    `json:"uptime_seconds"`           // see models.InstanceUptime
	HeldAttempts  int      `json:"held_attempts"`            // attempts still Claimed/Started while the worker is OFFLINE: lost-run candidates; 0 otherwise
	PolicyCurrent *bool    `json:"policy_current,omitempty"` // false: this live process is still on an older PII policy than the last activation
}

type WorkerDetailResponse struct {
	Worker    WorkerDetailItem        `json:"worker"` // or a proper struct
	Freshness freshness.FreshnessInfo `json:"freshness"`
	Live      freshness.LiveInfo      `json:"live"`
}

type WorkerDetailItem struct {
	WorkerListItem
	ActiveAttempts    []models.Attempt `json:"active_attempts"`
	HeldByOffline     []models.Attempt `json:"held_by_offline"` // PRD s42: active_attempts again, but only while the worker is OFFLINE (lost-run candidates)
	RecentCompletions []models.Attempt `json:"recent_completions"`
	RecentFailures    []models.Attempt `json:"recent_failures"`
	Alerts            []models.Alert   `json:"alerts"`
	ActiveAlertCount  int              `json:"active_alert_count"`
}

func GetWorkers(c *gin.Context) {
	query := database.DB.WithContext(c.Request.Context()).Model(&models.Worker{})

	p, err := pagination.ParseParams(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	query, total, err := pagination.ApplyPagination(query, p, "started_at", &models.Worker{})
	if err != nil {
		fmt.Println("[Database] Failed to paginate workers:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to paginate workers"})
		return
	}

	var workers []models.Worker
	if err := query.Order("started_at DESC").Find(&workers).Error; err != nil {
		fmt.Println("[Database] Failed to fetch workers:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch workers"})
		return
	}

	seenWorker := make(map[string]bool)
	latestWorkers := make([]models.Worker, 0, len(workers))
	for _, w := range workers {
		if seenWorker[w.WorkerId] {
			continue
		}
		seenWorker[w.WorkerId] = true
		latestWorkers = append(latestWorkers, w)
	}
	workers = latestWorkers

	workerIDs := make([]string, 0, len(workers))
	for _, worker := range workers {
		workerIDs = append(workerIDs, worker.WorkerId)
	}

	var heartbeats []models.WorkerHeartbeat

	if len(workerIDs) > 0 {
		since := time.Now().UTC().Add(-24 * time.Hour)

		if err := database.DB.WithContext(c.Request.Context()).Where("worker_id IN ? AND occurred_at >= ?", workerIDs, since).Order("occurred_at DESC").Find(&heartbeats).Error; err != nil {
			fmt.Println("[Database] Failed to fetch worker heartbeats:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch worker heartbeats"})
			return
		}
	}

	latestHeartbeats := make(map[string]models.WorkerHeartbeat)

	for _, heartbeat := range heartbeats {
		if _, seen := latestHeartbeats[heartbeat.WorkerId]; seen {
			continue
		}

		latestHeartbeats[heartbeat.WorkerId] = heartbeat
	}

	held, err := heldAttemptCounts(c.Request.Context(), workerIDs)
	if err != nil {
		fmt.Println("[Database] Failed to count held attempts:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to count attempts held by workers"})
		return
	}
	currentPolicy := currentPolicyChecksum(c.Request.Context())
	now := time.Now().UTC()

	var result []WorkerListItem

	for _, worker := range workers {
		var hb *models.WorkerHeartbeat
		if heartbeat, ok := latestHeartbeats[worker.WorkerId]; ok {
			h := heartbeat
			hb = &h
		}
		result = append(result, workerItemFor(worker, hb, held[worker.WorkerId], currentPolicy, now))
	}

	var lastTS time.Time
	var lastID uint

	if len(workers) > 0 {
		lastTS = workers[len(workers)-1].StartedAt
		lastID = workers[len(workers)-1].ID
	}

	page := pagination.BuildPageInfo(p, len(workers), lastTS, lastID, total)

	var newestLastEvent time.Time          // newestLastEvent  time.Time
	for _, heartbeat := range heartbeats { // you already have this map
		if heartbeat.OccurredAt.After(newestLastEvent) {
			newestLastEvent = heartbeat.OccurredAt
		}
	}

	watermark, err := freshness.CurrentWatermark(c.Request.Context())
	if err != nil {
		fmt.Println("failed to compute watermark:", err)
	}

	c.JSON(http.StatusOK, gin.H{
		"workers":   result,
		"page":      page,
		"freshness": freshness.FreshnessFrom(newestLastEvent),
		"live":      freshness.LiveInfo{Watermark: watermark},
	})
}

func GetWorkerDetail(c *gin.Context) {
	workerID := c.Param("worker_id")

	var worker models.Worker
	if err := database.DB.WithContext(c.Request.Context()).Where("worker_id = ?", workerID).Order("started_at DESC").First(&worker).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "worker not found"})
			return
		}

		fmt.Println("[Database] Failed to fetch worker:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch worker"})
		return
	}

	var latestHeartbeat models.WorkerHeartbeat
	if err := database.DB.WithContext(c.Request.Context()).Where("worker_id = ?", workerID).Order("occurred_at DESC").First(&latestHeartbeat).Error; err != nil {
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			fmt.Println("[Database] Failed to fetch worker heartbeat:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch worker heartbeat"})
			return
		}
	}

	var attempts []models.Attempt
	if err := database.DB.WithContext(c.Request.Context()).Where("worker_id = ?", workerID).Order("started_at DESC").Find(&attempts).Error; err != nil {
		fmt.Println("[Database] Failed to fetch worker attempts:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch worker attempts"})
		return
	}

	var alerts []models.Alert
	if err := database.DB.WithContext(c.Request.Context()).Where("subject_type = ? AND subject_id = ?", "WORKER", workerID).Find(&alerts).Error; err != nil {
		fmt.Println("[Database] Failed to fetch worker alerts:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch worker alerts"})
		return
	}

	activeAttempts := make([]models.Attempt, 0)
	recentCompletions := make([]models.Attempt, 0)
	recentFailures := make([]models.Attempt, 0)

	for _, attempt := range attempts {
		if attempt.Status == "Claimed" || attempt.Status == "Started" {
			activeAttempts = append(activeAttempts, attempt)
		}

		if attempt.Status == "Succeeded" {
			recentCompletions = append(recentCompletions, attempt)
		}

		if attempt.Status == "Failed" || attempt.Status == "Abandoned" {
			recentFailures = append(recentFailures, attempt)
		}
	}

	activeAlertCount := 0
	for _, alert := range alerts {
		if alert.Status == "OPEN" {
			activeAlertCount++
		}
	}

	freshnessInfo := freshness.FreshnessFrom(latestHeartbeat.OccurredAt)
	watermark, err := freshness.CurrentWatermark(c.Request.Context())
	if err != nil {
		fmt.Println("failed to compute watermark:", err)
	}

	var hb *models.WorkerHeartbeat
	if !latestHeartbeat.OccurredAt.IsZero() {
		hb = &latestHeartbeat
	}
	base := workerItemFor(worker, hb, len(activeAttempts), currentPolicyChecksum(c.Request.Context()), time.Now().UTC())
	item := WorkerDetailItem{
		WorkerListItem:    base,
		ActiveAttempts:    activeAttempts,
		RecentCompletions: recentCompletions,
		RecentFailures:    recentFailures,
		Alerts:            alerts,
		ActiveAlertCount:  activeAlertCount,
	}
	// PRD s42: the attempts a worker is holding while it is offline, listed in full (the ones to look at first)
	if base.Health == "OFFLINE" {
		item.HeldByOffline = activeAttempts
	} else {
		item.HeldByOffline = []models.Attempt{}
	}

	c.JSON(http.StatusOK, WorkerDetailResponse{
		Worker:    item,
		Freshness: freshnessInfo,
		Live:      freshness.LiveInfo{Watermark: watermark},
	})
}

// ScheduleListItem is a schedule plus the server's roll-up of its recent runs (late starts, how they ended). RFC-009 §25.
type ScheduleListItem struct {
	models.ScheduleDefinition
	RunSummary models.ScheduleRunSummary `json:"run_summary"`
}

func GetSchedules(c *gin.Context) {
	query := database.DB.WithContext(c.Request.Context()).Model(&models.ScheduleDefinition{})

	p, err := pagination.ParseParams(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}

	query = ApplyQueryFilters(c, query, []QueryFilter{
		{Param: "enabled", Column: "enabled"},
		{Param: "schedule_id", Column: "schedule_id"},
	})

	query, total, err := pagination.ApplyPagination(query, p, "created_at", &models.ScheduleDefinition{})
	if err != nil {
		fmt.Println("[Database] Failed to paginate schedules:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to paginate schedules"})
		return
	}

	var schedules []models.ScheduleDefinition
	if err := query.Find(&schedules).Error; err != nil {
		fmt.Println("[Database] Failed to fetch schedules:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch schedules"})
		return
	}

	var lastTS time.Time
	var lastID uint

	if len(schedules) > 0 {
		lastTS = schedules[len(schedules)-1].CreatedAt
		lastID = schedules[len(schedules)-1].ID
	}

	page := pagination.BuildPageInfo(p, len(schedules), lastTS, lastID, total)

	var newestLastEvent time.Time

	for _, schedule := range schedules {
		if schedule.UpdatedAt.After(newestLastEvent) {
			newestLastEvent = schedule.UpdatedAt
		}
	}

	watermark, err := freshness.CurrentWatermark(c.Request.Context())
	if err != nil {
		fmt.Println("failed to compute watermark:", err)
	}

	items := make([]ScheduleListItem, 0, len(schedules))
	for _, schedule := range schedules {
		_, runs, err := loadScheduleRuns(c.Request.Context(), schedule.ScheduleId)
		if err != nil {
			fmt.Println("[Database] Failed to fetch schedule runs:", err)
			c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch schedule runs"})
			return
		}
		items = append(items, ScheduleListItem{ScheduleDefinition: schedule, RunSummary: summarizeRuns(runs)})
	}

	c.JSON(http.StatusOK, gin.H{
		"schedules": items,
		"page":      page,
		"freshness": freshness.FreshnessFrom(newestLastEvent),
		"live": freshness.LiveInfo{
			Watermark: watermark,
		},
	})
}

type ScheduleDetailResponse struct {
	Schedule     models.ScheduleDefinition     `json:"schedule"`
	RecentRuns   []ScheduleRunItem             `json:"recent_runs"`
	RunSummary   models.ScheduleRunSummary     `json:"run_summary"`
	Annotations  []models.MonitoringAnnotation `json:"annotations"`
	NextExpected *time.Time                    `json:"next_expected_at,omitempty"`

	// RFC-002 §14 / RFC-005 §7: the occurrence ledger answers "what should have run recently" and "was a run created
	// for each expected occurrence", including the occurrences that were SKIPPED and so have no run. Additive.
	Projection  *models.ScheduleProjection  `json:"projection"`
	Occurrences []models.ScheduleOccurrence `json:"occurrences"`

	Freshness freshness.FreshnessInfo `json:"freshness"`
	Live      freshness.LiveInfo      `json:"live"`
}

type ScheduleRunItem struct {
	RunID         string     `json:"run_id"`
	ExpectedAt    time.Time  `json:"expected_at"`
	CreatedAt     time.Time  `json:"created_at"`
	StartedAt     *time.Time `json:"started_at,omitempty"`
	Status        string     `json:"status"`
	CreationDrift float64    `json:"creation_drift_seconds"`
	StartDrift    *float64   `json:"start_drift_seconds,omitempty"`
}

// loadScheduleRuns returns a schedule's 100 newest runs and each one's drift. The detail endpoint and the list's run summary both read it,
// so the two can never disagree about what "recent" means.
func loadScheduleRuns(ctx context.Context, scheduleID string) ([]models.Task, []ScheduleRunItem, error) {
	var tasks []models.Task
	if err := database.DB.WithContext(ctx).Where("schedule_id = ?", scheduleID).Order("created_at DESC").Limit(100).Find(&tasks).Error; err != nil {
		return nil, nil, err
	}

	jobIDs := make([]string, 0, len(tasks))
	for _, task := range tasks {
		jobIDs = append(jobIDs, task.JobId)
	}

	var projections []models.RunProjection
	if len(jobIDs) > 0 {
		if err := database.DB.WithContext(ctx).Where("job_id IN ?", jobIDs).Find(&projections).Error; err != nil {
			return nil, nil, err
		}
	}

	projectionMap := make(map[string]models.RunProjection, len(projections))
	for _, projection := range projections {
		projectionMap[projection.JobId] = projection
	}

	recentRuns := make([]ScheduleRunItem, 0, len(tasks))

	for _, task := range tasks {
		item := ScheduleRunItem{
			RunID:         task.JobId,
			ExpectedAt:    task.ExpectedAt,
			CreatedAt:     task.CreatedAt,
			Status:        task.Status,
			CreationDrift: task.CreatedAt.Sub(task.ExpectedAt).Seconds(),
		}

		if projection, ok := projectionMap[task.JobId]; ok {
			if !projection.StartedAt.IsZero() {
				startedAt := projection.StartedAt
				startDrift := startedAt.Sub(task.ExpectedAt).Seconds()

				item.StartedAt = &startedAt
				item.StartDrift = &startDrift
			}
		}

		recentRuns = append(recentRuns, item)
	}

	return tasks, recentRuns, nil
}

// summarizeRuns rolls recent runs up for the list and the detail response (RFC-009 §25: counted here, not in the browser).
func summarizeRuns(runs []ScheduleRunItem) models.ScheduleRunSummary {
	statuses := make([]string, len(runs))
	drifts := make([]*float64, len(runs))
	for i, r := range runs {
		statuses[i], drifts[i] = r.Status, r.StartDrift
	}
	return models.SummarizeScheduleRuns(statuses, drifts)
}

func GetScheduleDetail(c *gin.Context) {
	scheduleID := c.Param("schedule_id")

	var schedule models.ScheduleDefinition
	if err := database.DB.WithContext(c.Request.Context()).Where("schedule_id = ?", scheduleID).First(&schedule).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "schedule not found"})
			return
		}

		fmt.Println("[Database] Failed to fetch schedule:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch schedule"})
		return
	}

	tasks, recentRuns, err := loadScheduleRuns(c.Request.Context(), scheduleID)
	if err != nil {
		fmt.Println("[Database] Failed to fetch schedule runs:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch schedule runs"})
		return
	}

	var annotations []models.MonitoringAnnotation
	if err := database.DB.WithContext(c.Request.Context()).Where("subject_type = ? AND subject_id = ?", "SCHEDULE", scheduleID).Order("derived_at DESC").Find(&annotations).Error; err != nil {
		fmt.Println("[Database] Failed to fetch schedule annotations:", err)
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to fetch schedule annotations"})
		return
	}

	var nextExpected *time.Time
	if !schedule.NextRunAt.IsZero() {
		nextExpected = &schedule.NextRunAt
	}

	var newestLastEvent time.Time

	if schedule.UpdatedAt.After(newestLastEvent) {
		newestLastEvent = schedule.UpdatedAt
	}

	for _, task := range tasks {
		if task.CreatedAt.After(newestLastEvent) {
			newestLastEvent = task.CreatedAt
		}
	}

	for _, annotation := range annotations {
		if annotation.DerivedAt.After(newestLastEvent) {
			newestLastEvent = annotation.DerivedAt
		}
	}

	freshnessInfo := freshness.FreshnessFrom(newestLastEvent)

	watermark, err := freshness.CurrentWatermark(c.Request.Context())
	if err != nil {
		fmt.Println("failed to compute watermark:", err)
	}

	scheduleProjection, occurrences := events.LoadScheduleMonitoring(c.Request.Context(), schedule.ScheduleId, 50)

	c.JSON(http.StatusOK, ScheduleDetailResponse{
		Schedule:     schedule,
		RecentRuns:   recentRuns,
		RunSummary:   summarizeRuns(recentRuns),
		Annotations:  annotations,
		NextExpected: nextExpected,
		Projection:   scheduleProjection,
		Occurrences:  occurrences,

		Freshness: freshnessInfo,
		Live: freshness.LiveInfo{
			Watermark: watermark,
		},
	})
}
