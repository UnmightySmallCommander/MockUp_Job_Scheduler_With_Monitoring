package handlers

import (
	"net/http"
	"sort"
	"time"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/health"
	"MTL_Scheduler_PII_Test/internal/live"
	"MTL_Scheduler_PII_Test/internal/metrics"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD s48 requires Prometheus-format metrics alongside the JSON /metrics endpoint.
//
// Keep labels to a small set of known values. IDs or user-created job types could
// create thousands of unique time series and overload the monitoring system.
// Latencies use recent data; missing measurements are omitted rather than reported as zero.
const (
	latencyWindow = time.Hour
	latencyRows   = 1000
)

// Report median, p95, and p99 to show typical performance and slower cases.
var latencyQuantiles = []float64{0.5, 0.95, 0.99}

// Small helper to build one metric sample from its labels and numeric value.
func g(labels map[string]string, v float64) metrics.Sample {
	return metrics.Sample{Labels: labels, Value: v}
}

// Turns alternating key/value strings into labels.
// Example: lbl("queue", "emails") -> {"queue": "emails"}.
func lbl(kv ...string) map[string]string {
	m := map[string]string{}
	for i := 0; i+1 < len(kv); i += 2 {
		m[kv[i]] = kv[i+1]
	}
	return m
}

// Counts database rows, optionally applying a filter.
// The request context lets the database query stop if the request is cancelled.
func count(c *gin.Context, model any, where string, args ...any) float64 {
	var n int64
	q := database.DB.WithContext(c.Request.Context()).Model(model)
	if where != "" {
		q = q.Where(where, args...)
	}
	q.Count(&n)
	return float64(n)
}

// The timestamps needed to calculate queue, execution, and scheduling delays.
type latencyRow struct {
	AttemptNumber int
	ClaimedAt     time.Time
	StartedAt     time.Time
	FinishedAt    time.Time
	PublishedAt   *time.Time
	ExpectedAt    time.Time
}

// Builds one metric family containing the requested quantiles.
// If there are no valid measurements, no samples are added.
func quantileFamily(name, help string, vals []float64) metrics.Family {
	f := metrics.Family{Name: name, Help: help, Type: "gauge"}
	for _, q := range latencyQuantiles {
		if v, ok := metrics.Quantile(vals, q); ok {
			f.Samples = append(f.Samples, g(lbl("quantile", trimQ(q)), v))
		}
	}
	return f
}

// Formats quantiles as the labels expected by the metrics output.
func trimQ(q float64) string {
	switch q {
	case 0.5:
		return "0.5"
	case 0.95:
		return "0.95"
	}
	return "0.99"
}

// Calculates elapsed seconds only when both timestamps look valid and the
// end time is not earlier than the start. Invalid measurements are skipped.
func secs(a, b time.Time) (float64, bool) {
	if a.Year() < 2000 || b.Year() < 2000 || b.Before(a) {
		return 0, false
	}
	return b.Sub(a).Seconds(), true
}

// Builds all metric families. Keeping collection separate from the HTTP handler
// also lets tests call this function without making an HTTP request.
func GatherPrometheus(c *gin.Context) []metrics.Family {
	ctx := c.Request.Context()
	now := time.Now().UTC()
	var fams []metrics.Family

	// Helper for adding a named group of samples to the final response.
	add := func(name, help, typ string, s ...metrics.Sample) {
		fams = append(fams, metrics.Family{Name: name, Help: help, Type: typ, Samples: s})
	}

	// ---- Job totals
	// These describe overall workload volume and outcomes.
	// The counter values are calculated from stored database records.
	add("jobs_created_total", "Runs created.", "counter", g(nil, count(c, &models.Task{}, "")))
	add("jobs_started_total", "Attempts that started executing.", "counter", g(nil, count(c, &models.Attempt{}, "started_at > ?", time.Unix(0, 0))))
	add("jobs_completed_total", "Runs that completed.", "counter", g(nil, count(c, &models.Task{}, "status = ?", "Completed")))
	add("jobs_failed_total", "Runs that failed.", "counter", g(nil, count(c, &models.Task{}, "status = ?", "Failed")))
	add("jobs_retried_total", "Runs created as an automatic retry of a failed run.", "counter", g(nil, count(c, &models.Task{}, "parent_run_id <> '' AND source_run_id = ''")))

	// ---- Latencies over the recent window
	// Only inspect recent attempts, with a row limit to bound the work per scrape.
	// Each timestamp pair measures a different part of a job's lifecycle.
	since := now.Add(-latencyWindow)
	var rows []latencyRow
	database.DB.WithContext(ctx).Table("attempts").
		Select("attempts.attempt_number, attempts.claimed_at, attempts.started_at, attempts.finished_at, tasks.published_at, tasks.expected_at").
		Joins("JOIN tasks ON tasks.job_id = attempts.job_id").
		Where("attempts.claimed_at > ? AND attempts.deleted_at IS NULL", since).
		Order("attempts.claimed_at DESC").Limit(latencyRows).Scan(&rows)

	var queueLat, execDur, drift []float64
	for _, r := range rows {
		// Queue latency: when the task was published -> when a worker claimed it.
		if r.PublishedAt != nil {
			if v, ok := secs(*r.PublishedAt, r.ClaimedAt); ok {
				queueLat = append(queueLat, v)
			}
		}

		// Execution duration: when an attempt started -> when it finished.
		if v, ok := secs(r.StartedAt, r.FinishedAt); ok {
			execDur = append(execDur, v)
		}

		// Schedule drift is measured on the first attempt only, so retries
		// don't count as separate examples of the original scheduled start.
		if r.AttemptNumber == 1 {
			if v, ok := secs(r.ExpectedAt, r.StartedAt); ok {
				drift = append(drift, v)
			}
		}
	}

	// Total duration uses finished jobs, measuring from creation to completion
	// or failure. This is queried separately because it uses task timestamps.
	var done []models.Task
	database.DB.WithContext(ctx).Select("created_at, finished_at").
		Where("status IN ? AND finished_at > ?", []string{"Completed", "Failed"}, since).Order("finished_at DESC").Limit(latencyRows).Find(&done)
	var total []float64
	for _, t := range done {
		if v, ok := secs(t.CreatedAt, t.FinishedAt); ok {
			total = append(total, v)
		}
	}

	// Publish median, p95, and p99 for each latency type.
	// p95 means 95% of the measured values are at or below that value.
	fams = append(fams,
		quantileFamily("job_queue_latency_seconds", "Seconds from publish to a worker claiming the run (last hour).", queueLat),
		quantileFamily("job_execution_duration_seconds", "Seconds an attempt spent executing (last hour).", execDur),
		quantileFamily("job_total_duration_seconds", "Seconds from creation to a terminal state (last hour).", total),
		quantileFamily("job_schedule_drift_seconds", "Seconds between the expected start and the real first start (last hour).", drift),
	)

	// ---- Queue health
	// QueueHealth stores periodic snapshots. Sort newest-first and keep only
	// the first snapshot for each queue so stale samples don't replace fresh ones.
	var qh []models.QueueHealth
	database.DB.WithContext(ctx).Order("sampled_at DESC").Limit(200).Find(&qh)
	seen := map[string]bool{}
	var qDepth, qOld, qCons, qRate, qAge []metrics.Sample
	for _, q := range qh {
		if seen[q.QueueName] {
			continue
		}
		seen[q.QueueName] = true
		l := lbl("queue", q.QueueName)

		qDepth = append(qDepth, g(l, float64(q.StreamLength)))
		qOld = append(qOld, g(l, float64(q.OldestPendingAgeSeconds)))
		qCons = append(qCons, g(l, float64(q.ConsumerCount)))
		qRate = append(qRate, g(l, q.ThroughputPerMinute))

		// Shows whether the reported queue state itself is getting stale.
		qAge = append(qAge, g(l, now.Sub(q.SampledAt).Seconds()))
	}
	add("queue_depth", "Messages in the queue stream (latest sample).", "gauge", qDepth...)
	add("queue_oldest_message_age_seconds", "Age of the oldest pending message (latest sample).", "gauge", qOld...)
	add("queue_consumer_count", "Consumers on the queue (latest sample).", "gauge", qCons...)
	add("queue_processing_rate_per_minute", "Runs finished per minute (latest sample).", "gauge", qRate...)
	add("queue_sample_age_seconds", "How old the latest queue sample is.", "gauge", qAge...)

	// ---- Components and workers
	// Build the current health view first, then expose counts and heartbeat ages.
	var wHealth = map[string]int{}
	var compInst = map[[2]string]int{}
	var compHB, compOne []metrics.Sample
	var wHB []metrics.Sample
	workerSeen := map[string]bool{}
	if report, err := health.Build(ctx); err == nil {
		comps := report.Components

		// A component may have records from multiple process instances.
		// Newest-first lets us keep the current instance, not count old processes.
		sort.SliceStable(comps, func(i, j int) bool { return comps[i].StartedAt.After(comps[j].StartedAt) })
		newest := map[[2]string]bool{}
		for _, comp := range comps {
			key := [2]string{comp.ComponentType, comp.DisplayName}
			if newest[key] {
				continue // Older process of this component; don't count it again.
			}
			newest[key] = true
			compInst[[2]string{comp.ComponentType, comp.Health}]++

			// Emit one 0/1 sample per possible health state.
			// This lets monitoring query a component's state by label.
			for _, h := range []string{"HEALTHY", "DEGRADED", "OFFLINE", "UNKNOWN"} {
				v := 0.0
				if comp.Health == h {
					v = 1
				}
				compOne = append(compOne, g(lbl("component_type", comp.ComponentType, "component", comp.DisplayName, "health", h), v))
			}

			if comp.LastHeartbeat != nil {
				compHB = append(compHB, g(lbl("component_type", comp.ComponentType, "component", comp.DisplayName), now.Sub(*comp.LastHeartbeat).Seconds()))
			}

			if comp.ComponentType == "Worker" {
				wHealth[comp.Health]++

				// Record worker heartbeat age once per worker.
				if comp.LastHeartbeat != nil && !workerSeen[comp.DisplayName] {
					workerSeen[comp.DisplayName] = true
					wHB = append(wHB, g(lbl("worker_id", comp.DisplayName), now.Sub(*comp.LastHeartbeat).Seconds()))
				}
			}
		}
	}

	// Include every health category, even when its count is zero.
	var wCount []metrics.Sample
	for _, h := range []string{"HEALTHY", "DEGRADED", "OFFLINE", "UNKNOWN"} {
		wCount = append(wCount, g(lbl("health", h), float64(wHealth[h])))
	}
	add("worker_count", "Workers (newest process of each) by health.", "gauge", wCount...)

	// Read each worker's most recent heartbeat to expose current activity and capacity.
	var hbs []models.WorkerHeartbeat
	database.DB.WithContext(ctx).Raw("SELECT DISTINCT ON (worker_id) * FROM worker_heartbeats WHERE deleted_at IS NULL ORDER BY worker_id, occurred_at DESC").Scan(&hbs)
	var wActive, wCap []metrics.Sample
	for _, hb := range hbs {
		if !workerSeen[hb.WorkerId] {
			continue // Ignore workers absent from the health view to keep metrics consistent.
		}
		wActive = append(wActive, g(lbl("worker_id", hb.WorkerId), float64(hb.RunningAttempts)))
		wCap = append(wCap, g(lbl("worker_id", hb.WorkerId), float64(hb.Capacity)))
	}
	add("worker_active_jobs", "Attempts a worker is running (its latest heartbeat).", "gauge", wActive...)
	add("worker_capacity", "A worker's configured capacity (its latest heartbeat).", "gauge", wCap...)
	add("worker_heartbeat_age_seconds", "Seconds since a worker's last heartbeat.", "gauge", wHB...)

	// Count current component instances by type and health.
	var ci []metrics.Sample
	for k, n := range compInst {
		ci = append(ci, g(lbl("component_type", k[0], "health", k[1]), float64(n)))
	}
	add("component_instances", "Components (newest process of each) by type and health.", "gauge", ci...)
	add("component_heartbeat_age_seconds", "Seconds since a component's last heartbeat.", "gauge", compHB...)
	add("component_health", "1 for a component's current health word, 0 for the others.", "gauge", compOne...)

	// ---- PII monitoring
	// Count recorded findings by PII type and the action taken by the policy.
	// This exposes aggregate counts, not the actual sensitive values.
	type piiRow struct {
		Type, PolicyAction string
		N                  int64
	}
	var pr []piiRow
	database.DB.WithContext(ctx).Table("pii_records").Select("type, policy_action, COUNT(*) AS n").Where("deleted_at IS NULL").Group("type, policy_action").Scan(&pr)
	var ps []metrics.Sample
	for _, r := range pr {
		ps = append(ps, g(lbl("pii_type", r.Type, "action", r.PolicyAction), float64(r.N)))
	}
	add("pii_findings_total", "PII findings by type and the action taken.", "counter", ps...)

	// Count scan outcomes separately for task payloads and execution artifacts.
	// Keeping the target label distinguishes where scanning took place.
	type scanRow struct {
		ScanStatus string
		N          int64
	}
	var scans []metrics.Sample
	var scanErrors float64
	for _, src := range []struct{ target, table string }{{"payload", "tasks"}, {"artifact", "execution_artifacts"}} {
		var sr []scanRow
		database.DB.WithContext(ctx).Table(src.table).Select("scan_status, COUNT(*) AS n").Where("deleted_at IS NULL").Group("scan_status").Scan(&sr)
		for _, r := range sr {
			scans = append(scans, g(lbl("target", src.target, "status", r.ScanStatus), float64(r.N)))
			if r.ScanStatus == models.ScanError {
				scanErrors += float64(r.N)
			}
		}
	}
	add("pii_scan_total", "Scans by what was scanned and the outcome.", "counter", scans...)
	add("pii_scan_errors_total", "Scans that ended in SCAN_ERROR.", "counter", g(nil, scanErrors))

	// ---- Realtime delivery
	// These values describe this server process only. Browser-side polling fallback
	// is not visible here because it happens in the frontend.
	st := live.Snapshot()
	add("realtime_connections", "Live connections open on this process.", "gauge", g(nil, float64(st.ActiveConnections)))
	add("realtime_delivery_lag_seconds", "Lag of the last live event delivered by this process.", "gauge", g(nil, float64(st.LastDeliveryLagMs)/1000))

	// Report p95 delivery lag by event category, using recent samples from the live hub.
	var lagSamples []metrics.Sample
	for _, c := range live.CategoryLags() {
		lagSamples = append(lagSamples, g(lbl("category", c.Category), float64(c.P95Ms)/1000))
	}
	if len(lagSamples) > 0 {
		add("realtime_delivery_lag_p95_seconds", "p95 delivery lag of live events by category (newest 500 per category), this process only.", "gauge", lagSamples...)
	}

	// Expose the configured latency target alongside observed performance.
	add("realtime_p95_target_seconds", "The live delivery p95 target (LIVE_P95_TARGET_SECONDS).", "gauge", g(nil, float64(live.P95TargetMs())/1000))
	add("realtime_disconnect_total", "Live connections closed on this process.", "counter", g(nil, float64(st.DisconnectionsTotal)))
	add("realtime_resync_required_total", "Times a live client was told to resync.", "counter", g(nil, float64(st.ResyncsTotal)))

	return fams
}

// HTTP endpoint for Prometheus to scrape.
// Render converts the collected metric families into Prometheus text format.
func GetPrometheusMetrics(c *gin.Context) {
	c.Data(http.StatusOK, "text/plain; version=0.0.4; charset=utf-8", []byte(metrics.Render(GatherPrometheus(c))))
}
