package health

import (
	"MTL_Scheduler_PII_Test/internal/live"
	"strings"
	"testing"
	"time"
)

func envOf(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestParseThresholds_UnsetMeansTheDefaults(t *testing.T) {
	th, problems := ParseThresholds(envOf(nil))
	want := Thresholds{60 * time.Second, 60 * time.Second, 300 * time.Second, 90 * time.Second, 300 * time.Second}
	if len(problems) != 0 || th != want {
		t.Fatalf("got %+v %v, want %+v", th, problems, want)
	}
}

func TestParseThresholds_ReadsEachSetting(t *testing.T) {
	th, problems := ParseThresholds(envOf(map[string]string{
		EnvActivityDegradedAfter: "30", EnvTimerDegradedAfter: "40", EnvTimerOfflineAfter: "100", EnvGatewayDegradedAfter: "50", EnvGatewayOfflineAfter: "200",
	}))
	want := Thresholds{30 * time.Second, 40 * time.Second, 100 * time.Second, 50 * time.Second, 200 * time.Second}
	if len(problems) != 0 || th != want {
		t.Fatalf("got %+v %v", th, problems)
	}
}

func TestParseThresholds_RefusesEachBadValue(t *testing.T) {
	cases := []struct {
		name string
		kv   map[string]string
		want string
	}{
		{"not a number", map[string]string{EnvActivityDegradedAfter: "x"}, "whole number of seconds"},
		{"zero", map[string]string{EnvTimerOfflineAfter: "0"}, "whole number of seconds"},
		{"negative", map[string]string{EnvGatewayDegradedAfter: "-1"}, "whole number of seconds"},
		{"over a day", map[string]string{EnvGatewayOfflineAfter: "86401"}, "whole number of seconds"},
		{"timer degraded equals offline", map[string]string{EnvTimerDegradedAfter: "100", EnvTimerOfflineAfter: "100"}, "shorter than " + EnvTimerOfflineAfter},
		{"gateway degraded equals offline", map[string]string{EnvGatewayDegradedAfter: "100", EnvGatewayOfflineAfter: "100"}, "shorter than " + EnvGatewayOfflineAfter},
		{"timer degraded not below offline", map[string]string{EnvTimerDegradedAfter: "300"}, "shorter than " + EnvTimerOfflineAfter},
		{"gateway degraded not below offline", map[string]string{EnvGatewayDegradedAfter: "400"}, "shorter than " + EnvGatewayOfflineAfter},
	}
	for _, c := range cases {
		_, problems := ParseThresholds(envOf(c.kv))
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), c.want) {
			t.Errorf("%s: %v, want a problem mentioning %q", c.name, problems, c.want)
		}
	}
}

func TestParseThresholds_AcceptsADayExactly(t *testing.T) {
	if _, p := ParseThresholds(envOf(map[string]string{EnvGatewayOfflineAfter: "86400"})); len(p) != 0 {
		t.Fatalf("refused 24h: %v", p)
	}
}

func TestConfigureThresholds_AppliesAndAFailureChangesNothing(t *testing.T) {
	a, td, to, gd, go_ := activityDegradedAfter, timerDegradedAfter, timerOfflineAfter, gatewayDegradedAfter, gatewayOfflineAfter
	t.Cleanup(func() {
		activityDegradedAfter, timerDegradedAfter, timerOfflineAfter, gatewayDegradedAfter, gatewayOfflineAfter = a, td, to, gd, go_
	})
	if err := ConfigureThresholds(envOf(map[string]string{
		EnvActivityDegradedAfter: "11", EnvTimerDegradedAfter: "12", EnvTimerOfflineAfter: "13", EnvGatewayDegradedAfter: "14", EnvGatewayOfflineAfter: "15",
	})); err != nil {
		t.Fatal(err)
	}
	if activityDegradedAfter != 11*time.Second || timerDegradedAfter != 12*time.Second || timerOfflineAfter != 13*time.Second ||
		gatewayDegradedAfter != 14*time.Second || gatewayOfflineAfter != 15*time.Second {
		t.Fatalf("not applied: %v %v %v %v %v", activityDegradedAfter, timerDegradedAfter, timerOfflineAfter, gatewayDegradedAfter, gatewayOfflineAfter)
	}
	if err := ConfigureThresholds(envOf(map[string]string{EnvActivityDegradedAfter: "99", EnvTimerOfflineAfter: "bad"})); err == nil {
		t.Fatal("a bad setting was accepted")
	}
	if activityDegradedAfter != 11*time.Second {
		t.Fatalf("a failed configure changed a threshold: %v", activityDegradedAfter)
	}
}

func TestDefaultsAreUnchanged(t *testing.T) {
	if DefaultActivityDegradedAfter != 60*time.Second || DefaultTimerDegradedAfter != 60*time.Second || DefaultTimerOfflineAfter != 300*time.Second ||
		DefaultGatewayDegradedAfter != 90*time.Second || DefaultGatewayOfflineAfter != 300*time.Second {
		t.Fatal("a default moved: every deployment that sets nothing would change behaviour")
	}
}

// the configured thresholds are what the verdicts actually use, not just what ConfigureThresholds stores
func TestConfiguredThresholdsDriveTheDerivedVerdicts(t *testing.T) {
	a, td, to, gd, go_ := activityDegradedAfter, timerDegradedAfter, timerOfflineAfter, gatewayDegradedAfter, gatewayOfflineAfter
	t.Cleanup(func() {
		activityDegradedAfter, timerDegradedAfter, timerOfflineAfter, gatewayDegradedAfter, gatewayOfflineAfter = a, td, to, gd, go_
	})

	sweepAgo := func(age time.Duration) string {
		in := baseInputs()
		in.AlertSweep = Observation{At: now0.Add(-age), Has: true}
		return byKind(t, DerivedComponents(in), "ALERT_EVALUATOR").Status
	}
	gatewayAgo := func(age time.Duration) string {
		in := baseInputs()
		at := now0.Add(-age)
		in.Live = live.Stats{ActiveConnections: 1, LastHeartbeatAt: &at}
		return byKind(t, DerivedComponents(in), "REALTIME_GATEWAY").Status
	}
	projectorAgo := func(age time.Duration) string {
		in := baseInputs()
		in.Busy = true
		in.Projection = Observation{At: now0.Add(-age), Has: true}
		return byKind(t, DerivedComponents(in), "MONITORING_PROJECTOR").Status
	}

	if sweepAgo(30*time.Second) != "HEALTHY" || gatewayAgo(60*time.Second) != "HEALTHY" || projectorAgo(30*time.Second) != "HEALTHY" {
		t.Fatal("with the defaults 30s / 60s / 30s are all healthy")
	}
	if err := ConfigureThresholds(envOf(map[string]string{
		EnvActivityDegradedAfter: "10", EnvTimerDegradedAfter: "20", EnvTimerOfflineAfter: "40", EnvGatewayDegradedAfter: "30", EnvGatewayOfflineAfter: "50",
	})); err != nil {
		t.Fatal(err)
	}
	if got := sweepAgo(30 * time.Second); got != "DEGRADED" {
		t.Errorf("alert sweep 30s old with degraded=20s offline=40s: %s, want DEGRADED", got)
	}
	if got := sweepAgo(45 * time.Second); got != "OFFLINE" {
		t.Errorf("alert sweep 45s old with offline=40s: %s, want OFFLINE", got)
	}
	if got := gatewayAgo(40 * time.Second); got != "DEGRADED" {
		t.Errorf("gateway ping 40s old with degraded=30s offline=50s: %s, want DEGRADED", got)
	}
	if got := gatewayAgo(60 * time.Second); got != "OFFLINE" {
		t.Errorf("gateway ping 60s old with offline=50s: %s, want OFFLINE", got)
	}
	if got := projectorAgo(30 * time.Second); got != "DEGRADED" {
		t.Errorf("projection 30s behind with work in flight and degraded=10s: %s, want DEGRADED", got)
	}
}
