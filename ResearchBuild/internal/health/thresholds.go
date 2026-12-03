package health

import (
	"fmt"
	"strconv"
	"strings"
	"time"
)

// PRD s57 "Configuration": the thresholds that judge the project components that are not a registered process (the alert sweep and the
// live gateway) and the activity-fed subsystems (event ingestion, projection). Worker, scheduler and reclaimer heartbeats are judged by
// models.HeartbeatDegradedAfter / HeartbeatOfflineAfter instead.
//
// Read ONCE at start-up (ConfigureThresholds), like the heartbeat thresholds. Every process that serves the API must be given the same
// settings.

const (
	DefaultActivityDegradedAfter = 60 * time.Second
	DefaultTimerDegradedAfter    = 60 * time.Second
	DefaultTimerOfflineAfter     = 300 * time.Second
	DefaultGatewayDegradedAfter  = 90 * time.Second
	DefaultGatewayOfflineAfter   = 300 * time.Second

	EnvActivityDegradedAfter = "COMPONENT_ACTIVITY_DEGRADED_AFTER_SECONDS"
	EnvTimerDegradedAfter    = "COMPONENT_TIMER_DEGRADED_AFTER_SECONDS"
	EnvTimerOfflineAfter     = "COMPONENT_TIMER_OFFLINE_AFTER_SECONDS"
	EnvGatewayDegradedAfter  = "LIVE_GATEWAY_DEGRADED_AFTER_SECONDS"
	EnvGatewayOfflineAfter   = "LIVE_GATEWAY_OFFLINE_AFTER_SECONDS"

	maxThreshold = 24 * time.Hour
)

// Thresholds is the full set, as parsed.
type Thresholds struct {
	ActivityDegraded, TimerDegraded, TimerOffline, GatewayDegraded, GatewayOffline time.Duration
}

// ParseThresholds takes a lookup function (so it can be tested) and returns the thresholds plus one message per problem. An unset
// setting is its default. Each is a whole number of seconds from 1 to 86400, and each degraded threshold must be shorter than its
// offline one (a pair is checked against the other's default when only one is set).
func ParseThresholds(getenv func(string) string) (Thresholds, []string) {
	var problems []string
	read := func(name string, def time.Duration) time.Duration {
		raw := strings.TrimSpace(getenv(name))
		if raw == "" {
			return def
		}
		n, err := strconv.Atoi(raw)
		if err != nil || n <= 0 || time.Duration(n)*time.Second > maxThreshold {
			problems = append(problems, fmt.Sprintf("%s must be a whole number of seconds from 1 to %d", name, int(maxThreshold.Seconds())))
			return def
		}
		return time.Duration(n) * time.Second
	}
	t := Thresholds{
		ActivityDegraded: read(EnvActivityDegradedAfter, DefaultActivityDegradedAfter),
		TimerDegraded:    read(EnvTimerDegradedAfter, DefaultTimerDegradedAfter),
		TimerOffline:     read(EnvTimerOfflineAfter, DefaultTimerOfflineAfter),
		GatewayDegraded:  read(EnvGatewayDegradedAfter, DefaultGatewayDegradedAfter),
		GatewayOffline:   read(EnvGatewayOfflineAfter, DefaultGatewayOfflineAfter),
	}
	if len(problems) > 0 {
		return t, problems
	}
	if t.TimerDegraded >= t.TimerOffline {
		problems = append(problems, fmt.Sprintf("%s (%s) must be shorter than %s (%s)", EnvTimerDegradedAfter, t.TimerDegraded, EnvTimerOfflineAfter, t.TimerOffline))
	}
	if t.GatewayDegraded >= t.GatewayOffline {
		problems = append(problems, fmt.Sprintf("%s (%s) must be shorter than %s (%s)", EnvGatewayDegradedAfter, t.GatewayDegraded, EnvGatewayOfflineAfter, t.GatewayOffline))
	}
	return t, problems
}

// ConfigureThresholds makes the parsed thresholds the ones in use. On any problem it changes nothing and returns an error naming the settings.
func ConfigureThresholds(getenv func(string) string) error {
	t, problems := ParseThresholds(getenv)
	if len(problems) > 0 {
		return fmt.Errorf("component thresholds: %s", strings.Join(problems, "; "))
	}
	activityDegradedAfter = t.ActivityDegraded
	timerDegradedAfter, timerOfflineAfter = t.TimerDegraded, t.TimerOffline
	gatewayDegradedAfter, gatewayOfflineAfter = t.GatewayDegraded, t.GatewayOffline
	return nil
}
