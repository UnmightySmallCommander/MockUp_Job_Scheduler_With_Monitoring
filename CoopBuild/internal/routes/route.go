package routes

import (
	"context"

	"github.com/gin-contrib/cors"
	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/auth"
	"MTL_Scheduler_PII_Test/internal/config"
	"MTL_Scheduler_PII_Test/internal/handlers"
)

// Response shape convention for this API, RFC-008 §13:
//
// Errors:     { "error": "<message>" }
//
// Lists:      { "<plural_resource>": [...], "page": {...} }
//             add "freshness" and "live" as extra sibling keys when the
//             data comes from a projection/health table, not from the
//             source-of-truth table itself.
//
// Details:    { "<resource>": {...}, "freshness": {...}, "live": {...} }
//             (skip freshness/live if the endpoint reads a source-of-truth
//             table directly, e.g. PIIRecord)
//
// Paths mostly match RFC-008 §13's example list. Where a route differs,
// that's a deliberate choice — the RFC states paths are non-normative.

func SetupRouter(ctx context.Context) *gin.Engine {
	r := gin.Default()

	r.Use(cors.New(cors.Config{
		AllowOrigins:     []string{"http://localhost:5173"},
		AllowMethods:     []string{"GET", "POST", "PUT", "PATCH", "DELETE", "OPTIONS"},
		AllowHeaders:     []string{"Origin", "Content-Type", "Accept", "X-API-Key"},
		AllowCredentials: false,
	}))

	// --- Timeline ---
	r.GET("/execution-chains/:execution_chain_id/timeline", auth.RequireScope("job.logs.read"), handlers.GetChainTimeline)
	r.GET("/runs/:run_id/timeline", auth.RequireScope("job.logs.read"), handlers.GetRunTimeline)
	r.GET("/runs/:run_id/artifacts", auth.RequireScope("job.logs.read"), handlers.GetRunArtifacts) // PRD s41: sanitized logs, results, errors
	r.POST("/runs/:run_id/cancel", auth.RequireScope("job.write"), handlers.PostCancelRun)         // PRD 7: only before it starts
	r.GET("/runs/:run_id/summary", auth.RequireScope("job.read"), handlers.GetRunSummary)          // PRD s60
	r.GET("/runs/:run_id/attempts", auth.RequireScope("job.read"), handlers.GetRunAttempts)        // PRD s58

	// --- Tasks & Runs ---
	r.POST("/tasks", auth.RequireScope("job.write"), handlers.CreateTask) // PRD §10.1
	r.GET("/runs", auth.RequireScope("job.read"), handlers.GetTask)       // RFC-008 §5.2, §13
	r.GET("/runs/:run_id", auth.RequireScope("job.read"), handlers.GetTaskDetail)
	r.POST("/runs/:run_id/rerun", auth.RequireScope("job.write"), handlers.RerunTaskPost) // creates a task, so it needs the same scope as POST /tasks

	// --- Worker ---
	r.GET("/workers", auth.RequireScope("job.read"), handlers.GetWorkers)
	r.GET("/workers/:worker_id", auth.RequireScope("job.read"), handlers.GetWorkerDetail)

	// --- Schedule ---
	r.GET("/schedules", auth.RequireScope("job.read"), handlers.GetSchedules)
	r.GET("/schedules/:schedule_id", auth.RequireScope("job.read"), handlers.GetScheduleDetail)

	// --- Queue ---
	r.GET("/queues", auth.RequireScope("queue.read"), handlers.GetQueues)
	r.GET("/queues/:queue_name", auth.RequireScope("queue.read"), handlers.GetQueue)

	// --- PII ---
	r.GET("/admin/pii-vault/:job_id", auth.RequireScope("pii.raw_value.read"), handlers.GetDecryptedPII) // RFC-006 §17
	r.POST("/pii/dry-run", auth.RequireScope("pii.policy.validate"), handlers.PostDryRun)                // RFC-006 §21
	r.GET("/pii/findings/summary", auth.RequireScope("pii.findings.read"), handlers.GetPIISummary)       // RFC-009 §25: counted here, not in the browser
	r.GET("/pii/findings", auth.RequireScope("pii.findings.read"), handlers.SearchPII)                   // RFC-008 §5.7, §13

	// --- PII Policy ---
	r.GET("/pii/policy", auth.RequireScope("pii.policy.read"), handlers.GetActivePolicy)                  // RFC-006 §16, RFC-008 §13
	r.POST("/pii/policy/reload", auth.RequireScope("pii.policy.activate"), handlers.PostReloadPolicy)     // RFC-006 §16
	r.POST("/pii/policy/rollback", auth.RequireScope("pii.policy.activate"), handlers.PostRollbackPolicy) // PRD 5, RFC-006 §16
	r.GET("/pii/policy/revisions", auth.RequireScope("pii.policy.read"), handlers.GetPolicyRevisions)     // PRD 5: what a rollback can go to

	r.GET("/pii/policy/history", auth.RequireScope("pii.policy.read"), handlers.GetPolicyHistory)     // RFC-006 §31
	r.GET("/pii/policy/rules", auth.RequireScope("pii.policy.read"), handlers.GetPolicyRules)         // RFC-006 §31
	r.GET("/pii/policy/detectors", auth.RequireScope("pii.policy.read"), handlers.GetPolicyDetectors) // RFC-006 §31

	// --- Runs & Monitoring ---
	//r.GET("/runs/:run_id/events", auth.RequireScope("job.logs.read"), handlers.GetEventByJobId)         // RFC-008 §6, §13 RETIRED
	r.GET("/projection/:job_id", auth.RequireScope("job.read"), handlers.GetRunProjectionByJobId)       // RFC-008 §5.3
	r.GET("/runs/:run_id/metrics", auth.RequireScope("job.read"), handlers.GetRunMetrics)               // RFC-008 §13
	r.GET("/execution-chains/:execution_chain_id", auth.RequireScope("job.read"), handlers.GetRunChain) // RFC-008 §13
	r.GET("/metrics", auth.RequireScope("job.read"), handlers.GetSystemMetrics)
	r.GET("/metrics/prometheus", auth.RequireScope("job.read"), handlers.GetPrometheusMetrics)                       // PRD s48
	r.GET("/monitoring/health", auth.RequireScope("job.read"), handlers.GetMonitoringHealth)                         // RFC-008 §5.1
	r.GET("/monitoring/rules", auth.RequireScope("job.read"), handlers.GetMonitoringRules)                           // PRD s47
	r.POST("/monitoring/rules/reload", auth.RequireScope("alerts.rules.reload"), handlers.PostReloadMonitoringRules) // PRD s47
	r.GET("/components/:instance_id", auth.RequireScope("job.read"), handlers.GetComponent)                          // PRD s58
	r.GET("/components", auth.RequireScope("job.read"), handlers.GetComponents)                                      // RFC-005 §7 Component Health Projection
	r.GET("/overview", auth.RequireScope("job.read"), handlers.GetOverview)

	// --- Scheduling ---
	r.PATCH("/schedules/:schedule_id/toggle", auth.RequireScope("job.write"), handlers.ToggleSchedule) // changes what runs, so it is a write

	// --- Alerts ---
	r.GET("/alerts/summary", auth.RequireScope("alerts.read"), handlers.GetAlertSummary)                            // RFC-009 §25: counted here, not in the browser
	r.GET("/alerts", auth.RequireScope("alerts.read"), handlers.GetAlerts)                                          // RFC-007 §13, RFC-008 §13
	r.POST("/alerts/:alert_id/acknowledge", auth.RequireScope("alerts.acknowledge"), handlers.PostAcknowledgeAlert) // RFC-007 §13
	r.POST("/alerts/rules/reload", auth.RequireScope("alerts.rules.reload"), handlers.PostReloadRules)              // RFC-007 §13
	r.GET("/live/alerts", auth.RequireScope("alerts.read"), handlers.GetLiveAlerts(ctx))
	r.GET("/live/activity", auth.RequireScope("job.read"), handlers.GetLive(ctx))

	// --- Debug ---
	// Destroys data, so it does not exist unless ENABLE_DEBUG_ENDPOINTS=true, and even then it needs its own scope.
	if config.DebugEndpointsEnabled() {
		r.DELETE("/debug/reset", auth.RequireScope("debug.reset"), handlers.ResetAllData)

		// Dashboard debug menu, demo/testing only: straight-to-DB inserts, no worker/scheduler/monitor process involved.
		// Creating a task is NOT here — POST /tasks above is the real pipeline and is not debug-gated.
		r.POST("/debug/schedules", auth.RequireScope("debug.write"), handlers.PostDebugCreateSchedule)
		r.POST("/debug/alerts", auth.RequireScope("debug.write"), handlers.PostDebugCreateAlert)

		// One button, one behaviour: the demo scenarios (internal/handlers/debug_scenarios.go). Every one of them is composed of
		// paths that already exist, so nothing here is a capability the system does not otherwise have.
		r.GET("/debug/scenarios", auth.RequireScope("debug.write"), handlers.GetDebugScenarios)
		r.POST("/debug/scenarios/:scenario_id", auth.RequireScope("debug.write"), handlers.PostDebugScenario)

		// Conditions the system is built to prevent or has no production trigger for, so a demo can show them at all.
		r.POST("/debug/rebuild", auth.RequireScope("debug.write"), handlers.PostDebugRebuild)                               // ?apply=true to repair
		r.POST("/debug/projections/:run_id/corrupt", auth.RequireScope("debug.write"), handlers.PostDebugCorruptProjection) // gives the rebuild something to find
		r.POST("/debug/runs/:run_id/duplicate-attempt", auth.RequireScope("debug.write"), handlers.PostDebugDuplicateAttempt)

		// Hard deletes, for clearing demo rows. Schedules take ?with_runs=true to drop the runs they fired as well.
		r.DELETE("/debug/attempts/:attempt_id", auth.RequireScope("debug.write"), handlers.DeleteDebugAttempt)
		r.DELETE("/debug/runs/:run_id", auth.RequireScope("debug.write"), handlers.DeleteDebugTask)
		r.DELETE("/debug/schedules/:schedule_id", auth.RequireScope("debug.write"), handlers.DeleteDebugSchedule)
		r.DELETE("/debug/alerts/:alert_id", auth.RequireScope("debug.write"), handlers.DeleteDebugAlert)
	}

	return r
}
