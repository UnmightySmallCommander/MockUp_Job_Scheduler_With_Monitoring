package worker

// A file mirror of every signal sweep, for the one experiment the database
// cannot record.
//
// WHY THIS EXISTS
//
// worker_signal_samples lives in Postgres. The correlated-silence experiment
// pauses Postgres. So for the entire window that experiment is about, the sweep
// can neither read the live worker set nor write a sample, and the data for the
// interesting minutes simply does not exist. Worse, it does not exist in a way
// that looks identical to the system having nothing to report.
//
// This file writes one JSON object per line, per sweep, to local disk, before
// Postgres is touched. During a Postgres outage the Redis half is still
// observable and is still written here, marked degraded. That turns "we have no
// data" into "we have the half that survived", which is the actual finding the
// experiment is after: when the shared dependency fails, what can still be
// seen?
//
// It is a research artifact, not a feature. Nothing reads it back at runtime
// and no decision depends on it. If the file cannot be written the sweep
// continues unaffected and says so once.

import (
	"encoding/json"
	"log/slog"
	"os"
	"sync"
	"time"

	"MTL_Scheduler_PII_Test/internal/models"
)

// sinkRecord is one line of the mirror.
//
// Kind distinguishes a normal sample from a degraded sweep, because the two
// carry different evidence and conflating them in analysis would be the same
// mistake as reading a missing row as a zero.
type sinkRecord struct {
	Kind     string                     `json:"kind"` // "sample" | "degraded"
	Arm      string                     `json:"arm"`
	SweepAt  time.Time                  `json:"sweep_at"`
	Sample   *models.WorkerSignalSample `json:"sample,omitempty"`
	Degraded *degradedSweep             `json:"degraded,omitempty"`
}

// degradedSweep is what a sweep can still see when Postgres is unreachable:
// Redis, and nothing else. No heartbeat age, no completion age, no live worker
// set — all three are Postgres-sourced.
//
// Consumers are keyed by Redis consumer name, which is the worker id
// (confirmed from source, worklog entry 10). The worker set here is therefore
// Redis's idea of the fleet, not Postgres's, and that difference is itself part
// of the result.
type degradedSweep struct {
	Reason    string             `json:"reason"`
	Truncated bool               `json:"truncated"`
	Consumers []degradedConsumer `json:"consumers"`
}

type degradedConsumer struct {
	Consumer        string `json:"consumer"`
	Seen            bool   `json:"seen"`
	Pending         int64  `json:"pending"`
	IdleMs          int64  `json:"idle_ms"`
	OldestPendingMs int64  `json:"oldest_pending_ms"`
	PendingEntries  int    `json:"pending_entries"`
}

var (
	sinkOnce     sync.Once
	sinkMu       sync.Mutex
	sinkFile     *os.File
	sinkDisabled bool
	sinkWarned   bool
)

// openSink prepares the mirror once.
//
//	SIGNAL_SINK_PATH   file to append to; default signal-samples.jsonl
//	                   set to "off" to disable
//
// Append mode on purpose: a restart during an experiment must not truncate the
// run that is already recorded.
func openSink() {
	path := os.Getenv("SIGNAL_SINK_PATH")
	if path == "" {
		path = "signal-samples.jsonl"
	}
	if path == "off" {
		sinkDisabled = true
		return
	}

	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		sinkDisabled = true
		slog.Error("signal sink: cannot open the mirror file, continuing without it",
			"path", path, "error", err)
		return
	}
	sinkFile = f
	slog.Info("signal sink open", "path", path)
}

// sinkWrite appends one record. Never returns an error: a research mirror must
// not be able to affect the system it is observing.
func sinkWrite(rec sinkRecord) {
	sinkOnce.Do(openSink)
	if sinkDisabled || sinkFile == nil {
		return
	}

	line, err := json.Marshal(rec)
	if err != nil {
		return
	}

	sinkMu.Lock()
	defer sinkMu.Unlock()
	if _, err := sinkFile.Write(append(line, '\n')); err != nil && !sinkWarned {
		sinkWarned = true
		slog.Error("signal sink: write failed, will not warn again", "error", err)
	}
}

// sinkSamples mirrors a normal sweep.
func sinkSamples(samples []models.WorkerSignalSample) {
	arm := string(ActiveArm())
	for i := range samples {
		s := samples[i]
		sinkWrite(sinkRecord{
			Kind:    "sample",
			Arm:     arm,
			SweepAt: s.ObservedAt,
			Sample:  &s,
		})
	}
}

// sinkDegraded mirrors a sweep that could not reach Postgres, recording
// whatever Redis would still answer.
func sinkDegraded(reason string, view redisGroupView) {
	rec := sinkRecord{
		Kind:    "degraded",
		Arm:     string(ActiveArm()),
		SweepAt: time.Now().UTC(),
		Degraded: &degradedSweep{
			Reason:    reason,
			Truncated: view.truncated,
		},
	}
	for name, f := range view.byConsumer {
		rec.Degraded.Consumers = append(rec.Degraded.Consumers, degradedConsumer{
			Consumer:        name,
			Seen:            f.seen,
			Pending:         f.pending,
			IdleMs:          f.idleMs,
			OldestPendingMs: f.oldestPendingMs,
			PendingEntries:  len(f.entries),
		})
	}
	sinkWrite(rec)
}
