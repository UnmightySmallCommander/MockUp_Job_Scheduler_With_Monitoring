package worker

// Fault injection for the adaptive-recovery study. Every injected fault lives
// in this file, so §5.5 can name one place when it says what was added to the
// system under measurement. Nothing here runs unless an INJECT_ variable is
// set, and with none set the behaviour is byte-identical to the unmodified
// system.
//
// WHY THIS EXISTS
//
// The central scenario is a worker that is alive and doing work while the
// detector cannot see it: heartbeat writes failing, Redis activity continuing.
// That condition cannot be produced any other way here. Stopping the process
// produces a dead worker. Pausing Postgres hits every worker at once, which is
// the correlated case and a different experiment. Network-level isolation is
// impossible because all three workers share one database.
//
// It is also not an exotic condition. The heartbeat in this system is a direct
// write to a database on the same host, so delivery essentially never fails —
// 11,004 consecutive intervals were measured with zero misses. In a deployment
// where the heartbeat crosses a network, that is the ordinary case rather than
// a fault. The injector supplies what the environment cannot.
//
// WHAT IS SUPPRESSED, AND WHAT IS NOT
//
// Only the heartbeat write. Attempt state, events and task results are left
// alone deliberately: the point is to separate "the detector's view of this
// worker went stale" from "this worker's work broke". A harsher injection that
// fails every write would conflate the two and make the result unreadable.
//
// The suppressed write behaves exactly as a genuine failure does — logged, not
// retried, loop continues — because StartHeartbeat already swallows write
// errors that way. Nothing about the worker's control flow changes.

import (
	"errors"
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"
)

// errInjectedHeartbeatFailure stands in for the database error a real failure
// would produce, so the log line is indistinguishable from the genuine one.
var errInjectedHeartbeatFailure = errors.New("injected: heartbeat write suppressed for the adaptive-recovery study")

type heartbeatInjection struct {
	workerID string        // only this worker is affected; the others are controls
	after    time.Duration // from this worker's first heartbeat attempt
	duration time.Duration // zero means "for the rest of the run"
}

var (
	injectOnce   sync.Once
	injectConfig *heartbeatInjection

	injectBaseMu sync.Mutex
	injectBase   = map[string]time.Time{}

	injectStateMu sync.Mutex
	injectActive  = map[string]bool{}
)

// loadHeartbeatInjection reads the configuration once.
//
//	INJECT_HB_FAIL_WORKER        worker_id to affect, e.g. w2
//	INJECT_HB_FAIL_AT_SECONDS    delay from that worker's first heartbeat
//	INJECT_HB_FAIL_FOR_SECONDS   how long to suppress; 0 or unset = forever
//
// Unset INJECT_HB_FAIL_WORKER disables the injector entirely.
func loadHeartbeatInjection() {
	worker := os.Getenv("INJECT_HB_FAIL_WORKER")
	if worker == "" {
		return
	}
	cfg := &heartbeatInjection{workerID: worker}
	if v, err := strconv.Atoi(os.Getenv("INJECT_HB_FAIL_AT_SECONDS")); err == nil && v > 0 {
		cfg.after = time.Duration(v) * time.Second
	}
	if v, err := strconv.Atoi(os.Getenv("INJECT_HB_FAIL_FOR_SECONDS")); err == nil && v > 0 {
		cfg.duration = time.Duration(v) * time.Second
	}
	injectConfig = cfg

	slog.Warn("HEARTBEAT FAILURE INJECTION ARMED",
		"worker_id", cfg.workerID,
		"starts_after", cfg.after,
		"lasts", cfg.duration,
		"note", "only the heartbeat write is suppressed; work and Redis activity continue")
}

// injectHeartbeatFailure reports whether this worker's heartbeat write should
// be suppressed right now.
//
// The window is measured from this worker's FIRST heartbeat attempt rather than
// from process start or wall-clock time, so the offset means the same thing
// however long startup took and whichever terminal was launched first. That
// makes a run reproducible from the environment variables alone.
//
// Entering and leaving the window are logged at WARN with the exact instant,
// because the analysis has to align sample rows against the injection and a
// remembered approximation is not good enough.
func injectHeartbeatFailure(workerID string) bool {
	injectOnce.Do(loadHeartbeatInjection)

	cfg := injectConfig
	if cfg == nil || cfg.workerID != workerID {
		return false
	}

	injectBaseMu.Lock()
	base, seen := injectBase[workerID]
	if !seen {
		base = time.Now()
		injectBase[workerID] = base
	}
	injectBaseMu.Unlock()

	elapsed := time.Since(base)
	inWindow := elapsed >= cfg.after &&
		(cfg.duration == 0 || elapsed < cfg.after+cfg.duration)

	injectStateMu.Lock()
	was := injectActive[workerID]
	if inWindow != was {
		injectActive[workerID] = inWindow
		if inWindow {
			slog.Warn("INJECTION START: heartbeat writes suppressed",
				"worker_id", workerID, "at", time.Now().UTC().Format(time.RFC3339Nano))
		} else {
			slog.Warn("INJECTION END: heartbeat writes resumed",
				"worker_id", workerID, "at", time.Now().UTC().Format(time.RFC3339Nano))
		}
	}
	injectStateMu.Unlock()

	return inWindow
}
