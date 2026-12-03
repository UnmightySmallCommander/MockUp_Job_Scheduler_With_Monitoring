package worker

import (
	"context"
	"log/slog"
	"time"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// signalSweepInterval is how often signals are sampled. Deliberately the same
// as reclaimInterval: the study is about what evidence is available to a
// recovery decision, not about sweeping more often, and a faster sweep here
// would make the samples describe a system nobody runs.
var signalSweepInterval = reclaimInterval

// signalPendingSampleSize caps the XPendingExt read per queue. The pending
// COUNT comes from XInfoConsumers and is exact; this only bounds how many
// entries are examined for their age.
var signalPendingSampleSize int64 = 500
var signalCollectTimeout = 10 * time.Second

// StartSignalSweep observes and records. It decides nothing.
//
// Every sweep it reads one sample per live worker, asks the active scorer for a
// value, keeps the sample in memory for the next scorer call, and writes it to
// worker_signal_samples for later analysis. No verdict is produced, no
// threshold is compared, and no recovery is triggered from any of it.
//
// That separation is the point. A sweep that only observes can be run against
// the unmodified system without changing what it is measuring.
//
// WHERE TO RUN IT. Normally one process, under ROLE=monitor. For an arm run it
// MUST share a process with the reclaimer (ROLE=reclaimer,monitor), because the
// scorer reads SignalHistory from memory and the recovery decision is taken in
// the reclaimer. Split across processes, every arm silently degrades to the
// baseline. See internal/worker/arms.go.
//
// ADAPTIVE-RECOVERY STUDY, 2026-11-05: two changes from the original.
//  1. Every sweep is mirrored to a local JSONL file before Postgres is touched
//     (signals_sink.go), so a Postgres outage cannot erase the window.
//  2. A sweep whose collection FAILS no longer returns silently. It records
//     what Redis can still answer, marked degraded. That is the entire
//     observable content of the correlated-failure experiment.
func StartSignalSweep(ctx context.Context) {
	// The research table migrates itself, so the entrypoint does not have to
	// know about it and nothing in the measured system's schema path changes.
	//
	// A failure here is no longer fatal to the sweep: the file mirror does not
	// need the table, and an experiment that pauses Postgres would otherwise
	// never get a sweep started at all.
	if err := database.DB.WithContext(ctx).AutoMigrate(&models.WorkerSignalSample{}); err != nil {
		slog.Error("signal sweep: could not create worker_signal_samples; continuing with the file mirror only", "error", err)
	}
	slog.Info("signal sweep started",
		"interval", signalSweepInterval,
		"scorer", scorerName(),
		"arm", ActiveArm())

	for {
		select {
		case <-ctx.Done():
			return
		default:
		}

		runSignalSweep(ctx)

		if !sleepCtx(ctx, signalSweepInterval) {
			return
		}
	}
}

// runSignalSweep is one pass, separated so a test can call it directly.
func runSignalSweep(ctx context.Context) {
	collectCtx, cancel := context.WithTimeout(ctx, signalCollectTimeout)
	defer cancel()

	samples, err := CollectSignals(collectCtx)
	if err != nil {
		slog.Error("signal sweep: collection failed, recording a degraded sweep from Redis only", "error", err)
		// Collection failing means the Postgres half is unavailable: the live
		// worker set, the heartbeat ages and the completion ages all come from
		// there. Redis is a different dependency and may be perfectly healthy,
		// so ask it directly and record the answer rather than losing the
		// sweep. This is the only evidence that exists during a database
		// outage, and the experiment is about exactly that.
		redisCtx, rcancel := context.WithTimeout(ctx, signalCollectTimeout)
		defer rcancel()
		sinkDegraded(err.Error(), collectRedisFacts(redisCtx, signalPendingSampleSize))
		return
	}
	if len(samples) == 0 {
		return
	}

	for i := range samples {
		score, version := ActiveScorer.Score(&samples[i], SignalHistory(samples[i].WorkerId))
		samples[i].Score = score
		samples[i].ScorerVersion = version
		rememberSample(samples[i])
	}

	// The mirror is written FIRST and unconditionally. If Postgres is on its way
	// down, the sweep that catches it on the way is the most valuable one in the
	// run, and it is the one most likely to fail to persist.
	sinkSamples(samples)

	// A failed write loses one sweep of analysis data from the table. It must
	// not stop the sweep, and it must not be silent either, because a gap in
	// the samples would otherwise look like a gap in the system's behaviour.
	if err := persistSamples(ctx, samples); err != nil {
		slog.Error("signal sweep: could not persist samples to Postgres; the file mirror still has them",
			"error", err, "count", len(samples))
	}
}

// scorerName reports which rule is active, for the startup log.
func scorerName() string {
	_, v := ActiveScorer.Score(&models.WorkerSignalSample{}, nil)
	return v
}

// signalSweepOnce runs a single pass immediately. Useful from a REPL or a test
// while deciding what the scorer should look at.
func signalSweepOnce(ctx context.Context) ([]models.WorkerSignalSample, error) {
	samples, err := CollectSignals(ctx)
	if err != nil {
		return nil, err
	}
	for i := range samples {
		score, version := ActiveScorer.Score(&samples[i], SignalHistory(samples[i].WorkerId))
		samples[i].Score = score
		samples[i].ScorerVersion = version
	}
	return samples, nil
}
