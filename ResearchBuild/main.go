package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	alerts "MTL_Scheduler_PII_Test/internal/alerting"
	"MTL_Scheduler_PII_Test/internal/auth"
	"MTL_Scheduler_PII_Test/internal/bootstrap"
	redisdb "MTL_Scheduler_PII_Test/internal/cache"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/events"
	"MTL_Scheduler_PII_Test/internal/handlers"
	"MTL_Scheduler_PII_Test/internal/health"
	"MTL_Scheduler_PII_Test/internal/live"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/monitorrules"
	pii "MTL_Scheduler_PII_Test/internal/pii"
	"MTL_Scheduler_PII_Test/internal/roles"
	"MTL_Scheduler_PII_Test/internal/routes"
	"MTL_Scheduler_PII_Test/internal/runlog"
	"MTL_Scheduler_PII_Test/internal/shutdown"
	"MTL_Scheduler_PII_Test/internal/worker"
)

func main() {
	godotenv.Load()

	// PRD s37: LOG_FORMAT=json makes every log line (run_id, attempt_id, worker_id, job_type included) a JSON object. Unset keeps the text format.
	if err := runlog.Setup(os.Getenv("LOG_FORMAT"), os.Stderr); err != nil {
		log.Fatal(err)
	}

	// Batch 5 (S3): refuse to start with a weak PII key or missing database settings, BEFORE anything is connected or served.
	// The error names the setting, never its value.
	if err := bootstrap.StartupChecks(); err != nil {
		log.Fatal(err)
	}

	// PRD s4.2: ROLE chooses which parts this process runs (default: all of them, as always). The checks above already refused a bad value.
	runRoles, _ := roles.Parse(os.Getenv("ROLE"))
	workerID, _ := roles.IDFromEnv(os.Getenv, roles.EnvWorkerID, roles.DefaultWorkerID)
	schedulerID, _ := roles.IDFromEnv(os.Getenv, roles.EnvSchedulerID, roles.DefaultSchedulerID)
	reclaimerID, _ := roles.IDFromEnv(os.Getenv, roles.EnvReclaimerID, roles.DefaultReclaimerID)
	httpAddr := os.Getenv(roles.EnvHTTPAddr)
	if httpAddr == "" {
		httpAddr = roles.DefaultHTTPAddr
	}
	// PRD s15: the heartbeat thresholds, read once. Every process of a deployment must be given the same two settings.
	if err := models.ConfigureHeartbeatThresholds(os.Getenv); err != nil {
		log.Fatal(err)
	}
	if err := live.ConfigureP95Target(os.Getenv); err != nil { // RFC-010 s2: LIVE_P95_TARGET_SECONDS, default 5
		log.Fatal(err)
	}
	if err := pii.ConfigureRawSettings(os.Getenv); err != nil { // RFC-006 s18: PII_STORE_RAW_VALUES, PII_FINGERPRINT_KEY_VERSION
		log.Fatal(err)
	}
	if err := redisdb.ConfigureQueues(os.Getenv); err != nil { // PRD s10.1: QUEUES, default tasks:stream
		log.Fatal(err)
	}
	if err := models.ConfigureRetryDelay(os.Getenv); err != nil { // PRD s60: the retry delay (RETRY_DELAY_SECONDS, default 10)
		log.Fatal(err)
	}
	if err := handlers.ConfigureLiveReplay(os.Getenv); err != nil { // PRD s57: LIVE_REPLAY_CAP, default 500
		log.Fatal(err)
	}
	if err := health.ConfigureThresholds(os.Getenv); err != nil {
		log.Fatal(err)
	}
	log.Printf("starting with roles: %s (heartbeat degraded after %s, offline after %s)", runRoles, models.HeartbeatDegradedAfter, models.HeartbeatOfflineAfter)

	database.ConnectDatabase()
	redisdb.ConnectRedis()

	if _, err := pii.ActivatePolicy(context.Background(), "policies/default.json", "STARTUP", "system"); err != nil {
		log.Fatal("Broken Policy, Stopping App", err)
	}

	if _, err := alerts.ActivateRules(context.Background(), "internal/alerting/rules.json", "system"); err != nil {
		log.Fatal("Broken Alerts Rules, Stopping App", err)
	}

	if _, err := monitorrules.Activate("internal/monitorrules/rules.json"); err != nil {
		log.Fatal("Broken Monitoring Rules, Stopping App", err)
	}

	if err := auth.LoadPrincipals("internal/auth/config.json"); err != nil {
		log.Fatal(err)
	}

	database.DB.AutoMigrate(
		&models.Task{}, &models.PIIRecord{},
		&models.EventEnvelope{}, &models.RunProjection{},
		&models.Worker{}, &models.WorkerHeartbeat{}, &models.QueueHealth{},
		&models.Attempt{}, &models.ExecutionChain{}, &models.ScheduleDefinition{},
		&models.MonitoringAnnotation{}, &models.MonitoringHealth{}, &models.PIIVault{}, &models.PolicyActivation{}, &models.PolicyRevision{},
		&models.Alert{}, &models.Notification{},
		// added by Batches 1-4: without these their tables are never created
		&models.ExecutionArtifact{}, &models.AuditRecord{}, &models.ScheduleSnapshot{},
		&models.ScheduleOccurrence{}, &models.ScheduleProjection{},
	)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	var srv *http.Server
	if runRoles.Has(roles.API) {
		r := routes.SetupRouter(ctx)

		srv = &http.Server{
			Addr:    httpAddr,
			Handler: r,
		}

		go func() {
			if err := srv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
				log.Printf("server error: %v", err)
			}
		}()

		// Always tail, even if this process runs every role: a standalone ROLE=worker process started alongside this one has its
		// own hub that no browser can reach, and this process has no way to know it exists. The DB poll is cheap either way.
		go events.StartLiveTail(ctx, time.Second)
	}

	if url := os.Getenv("ALERT_WEBHOOK_URL"); url != "" {
		adapter := alerts.NewWebhookAdapter(url)
		alerts.NotificationAdapters[adapter.Channel()] = adapter
	}

	var wg sync.WaitGroup

	// each role starts only its own loops; wg counts exactly the ones started
	start := func(run func()) {
		wg.Add(1)
		go func() { defer wg.Done(); run() }()
	}
	if runRoles.Has(roles.Worker) {
		start(func() { worker.SetupWorker(ctx, workerID) })
	}
	if runRoles.Has(roles.Reclaimer) {
		start(func() { worker.StartReclaimer(ctx, reclaimerID) })
	}
	if runRoles.Has(roles.Scheduler) {
		start(func() { worker.StartScheduler(ctx, schedulerID) })
	}
	if runRoles.Has(roles.Monitor) {
		start(func() { worker.StartQueueHealth(ctx) })
		start(func() { worker.StartMonitoringSweep(ctx) })
		start(func() { alerts.StartAlertsSweep(ctx) })
		// Batch 5 (M3): StartRetentionSweep existed but nothing started it, so retention never ran
		start(func() { worker.StartRetentionSweep(ctx) })
		// Adaptive-recovery study: observes and records only. Decides nothing,
		// triggers no recovery, and migrates its own table. Remove this line to
		// run the system exactly as it was.
		start(func() { worker.StartSignalSweep(ctx) })
	}

	fmt.Println("Running... press Ctrl+C to stop")
	<-ctx.Done()

	var phases []shutdown.Phase
	if srv != nil {
		phases = append(phases, shutdown.Phase{
			Name:    "http-server",
			Timeout: 10 * time.Second,
			Run: func(ctx context.Context) error {
				// RFC-004 §10 Graceful Shutdown: stop accepting new HTTP
				// requests first, so no new tasks enter the system while
				// the rest of shutdown proceeds.
				return srv.Shutdown(ctx)
			},
		})
	}
	phases = append(phases, []shutdown.Phase{
		{
			Name:    "background-workers",
			Timeout: 40 * time.Second, // comfortably longer than ProcessTask's 30s sleep
			Run: func(ctx context.Context) error {
				// Worker/reclaimer/scheduler were already told to stop via
				// the earlier ctx.Done() — this phase just waits (bounded)
				// for them to actually finish any in-flight work.
				return shutdown.WaitGroup(ctx, &wg)
			},
		},
		{
			Name:    "infra-connections",
			Timeout: 5 * time.Second,
			Run: func(ctx context.Context) error {
				if sqlDB, err := database.DB.DB(); err == nil {
					sqlDB.Close()
				}
				return redisdb.Client.Close()
			},
		},
	}...)
	shutdown.Run(context.Background(), phases)

	fmt.Println("Shutdown complete, exiting")
}
