package worker

// Clock skew injection for run 18, kept in its own file for the same reason
// inject.go is: §5.5 can name the places where the system under measurement
// was changed. Nothing here runs unless INJECT_CLOCK_SKEW_WORKER is set, and
// with it unset injectedNow is time.Now().UTC() and nothing else.
//
// WHY THIS FAULT IS WORTH A RUN
//
// Every other in-scope fault stops a write from happening. This one lets the
// write happen on time and makes the reader compute the wrong age for it. The
// worker is healthy, the row is present, every indicator reports at full
// confidence, and GATE 2 still declares the worker gone. It is the cleanest
// separation of "the heartbeat says dead" from "the worker is dead" that the
// system can produce, and unlike the heartbeat suppressor it needs no
// unrealistic asymmetry to set up: two machines whose clocks differ by more
// than the 30 second window is an ordinary deployment fault.
//
// WHAT IS SKEWED, AND WHAT IS NOT
//
// Only the OccurredAt stamped on this worker's own heartbeat rows. Attempt
// heartbeats, completions, Redis activity and the reclaimer's clock are all
// left alone, because the point is to move the measurement and nothing else.
// Skewing the process clock would move the indicators with it and the run
// would measure nothing.

import (
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"
)

type clockSkewInjection struct {
	workerID string
	behind   time.Duration
}

var (
	skewOnce   sync.Once
	skewConfig *clockSkewInjection
)

// loadClockSkew reads the configuration once.
//
//	INJECT_CLOCK_SKEW_WORKER     worker_id to affect, e.g. w2
//	INJECT_CLOCK_SKEW_SECONDS    how far behind to stamp; must exceed 30 to
//	                             carry the heartbeat past the freshness window
//
// Unset INJECT_CLOCK_SKEW_WORKER disables the injector entirely.
func loadClockSkew() {
	worker := os.Getenv("INJECT_CLOCK_SKEW_WORKER")
	if worker == "" {
		return
	}

	secs, err := strconv.Atoi(os.Getenv("INJECT_CLOCK_SKEW_SECONDS"))
	if err != nil || secs <= 0 {
		slog.Warn("clock skew injector: INJECT_CLOCK_SKEW_WORKER is set but INJECT_CLOCK_SKEW_SECONDS is not a positive number, injector disabled",
			"worker_id", worker)
		return
	}

	skewConfig = &clockSkewInjection{
		workerID: worker,
		behind:   time.Duration(secs) * time.Second,
	}

	slog.Warn("CLOCK SKEW INJECTOR ACTIVE - this worker's heartbeats are stamped in the past",
		"worker_id", worker,
		"behind", skewConfig.behind,
		"note", "the row is written on time; only the timestamp on it is wrong")
}

// injectedNow returns the timestamp to stamp on workerId's heartbeat.
//
// For every worker other than the configured one, and whenever the injector is
// off, this is exactly time.Now().UTC(), so w1 and w3 remain untouched controls
// in the same run.
func injectedNow(workerId string) time.Time {
	skewOnce.Do(loadClockSkew)

	now := time.Now().UTC()
	if skewConfig == nil || skewConfig.workerID != workerId {
		return now
	}
	return now.Add(-skewConfig.behind)
}
