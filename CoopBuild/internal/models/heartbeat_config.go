package models

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PRD s15 / s57: "exact thresholds must be configurable". The two heartbeat age thresholds live HERE and nowhere else. The monitoring
// sweep, the worker list, the worker detail, the component report, the overview and the derived worker health all read these two
// variables, so a worker can never be healthy in one view and offline in another.
//
// They are set ONCE, at start-up, from the environment (ConfigureHeartbeatThresholds) and never change while the process runs. Every
// process of a deployment (api, worker, ...) must therefore be given the same two settings: they are read in each process.

// HeartbeatEmitInterval is how often a component sends a heartbeat. A threshold below it would flag a healthy component.
const HeartbeatEmitInterval = 10 * time.Second

const (
	// DefaultHeartbeatDegradedAfter and DefaultHeartbeatOfflineAfter are what is used when nothing is configured (unchanged since Batch 5).
	DefaultHeartbeatDegradedAfter = 60 * time.Second
	DefaultHeartbeatOfflineAfter  = 300 * time.Second

	// maxHeartbeatThreshold: the worker list only looks at heartbeats from the last 24 hours, so a longer threshold could never be reached.
	maxHeartbeatThreshold = 24 * time.Hour

	EnvHeartbeatDegradedAfter = "HEARTBEAT_DEGRADED_AFTER_SECONDS"
	EnvHeartbeatOfflineAfter  = "HEARTBEAT_OFFLINE_AFTER_SECONDS"
)

// HeartbeatDegradedAfter: a heartbeat older than this makes the component DEGRADED. HeartbeatOfflineAfter: older than this, OFFLINE.
var (
	HeartbeatDegradedAfter = DefaultHeartbeatDegradedAfter
	HeartbeatOfflineAfter  = DefaultHeartbeatOfflineAfter
)

// ParseHeartbeatThresholds takes a lookup function (so it can be tested) and returns the degraded and offline thresholds plus one
// message for every problem. An unset setting means the default. Rules: whole seconds greater than zero; degraded must be longer than
// the heartbeat interval (or a healthy component would be flagged) and shorter than offline; neither may exceed 24 hours.
func ParseHeartbeatThresholds(getenv func(string) string) (time.Duration, time.Duration, []string) {
	var problems []string
	read := func(name string, def time.Duration) time.Duration {
		raw := strings.TrimSpace(getenv(name))
		if raw == "" {
			return def
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 {
			problems = append(problems, fmt.Sprintf("%s must be a whole number of seconds greater than 0", name))
			return def
		}
		return time.Duration(n) * time.Second
	}
	degraded := read(EnvHeartbeatDegradedAfter, DefaultHeartbeatDegradedAfter)
	offline := read(EnvHeartbeatOfflineAfter, DefaultHeartbeatOfflineAfter)
	if len(problems) > 0 {
		return degraded, offline, problems
	}
	if degraded <= HeartbeatEmitInterval {
		problems = append(problems, fmt.Sprintf("%s (%s) must be longer than the heartbeat interval (%s), or a healthy component would be flagged", EnvHeartbeatDegradedAfter, degraded, HeartbeatEmitInterval))
	}
	if degraded >= offline {
		problems = append(problems, fmt.Sprintf("%s (%s) must be shorter than %s (%s)", EnvHeartbeatDegradedAfter, degraded, EnvHeartbeatOfflineAfter, offline))
	}
	if offline > maxHeartbeatThreshold {
		problems = append(problems, fmt.Sprintf("%s must not be more than %d seconds", EnvHeartbeatOfflineAfter, int(maxHeartbeatThreshold.Seconds())))
	}
	return degraded, offline, problems
}

// ConfigureHeartbeatThresholds reads the two settings and, if they are valid, makes them the thresholds. On a problem it changes
// nothing and returns an error naming the setting (never a value other than the number that was wrong).
func ConfigureHeartbeatThresholds(getenv func(string) string) error {
	degraded, offline, problems := ParseHeartbeatThresholds(getenv)
	if len(problems) > 0 {
		return fmt.Errorf("heartbeat thresholds: %s", strings.Join(problems, "; "))
	}
	HeartbeatDegradedAfter, HeartbeatOfflineAfter = degraded, offline
	return nil
}
