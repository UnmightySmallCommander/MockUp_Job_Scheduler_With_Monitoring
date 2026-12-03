package models

import (
	"strings"
	"testing"
	"time"
)

func env(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }

func TestParseHeartbeatThresholds_UnsetMeansTheDefaults(t *testing.T) {
	d, o, problems := ParseHeartbeatThresholds(env(nil))
	if len(problems) != 0 || d != 60*time.Second || o != 300*time.Second {
		t.Fatalf("got %v %v %v; want 60s 300s and no problems", d, o, problems)
	}
}

func TestParseHeartbeatThresholds_ReadsBothSettings(t *testing.T) {
	d, o, problems := ParseHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "20", EnvHeartbeatOfflineAfter: " 90 "}))
	if len(problems) != 0 || d != 20*time.Second || o != 90*time.Second {
		t.Fatalf("got %v %v %v", d, o, problems)
	}
}

func TestParseHeartbeatThresholds_OneSettingIsCheckedAgainstTheOthersDefault(t *testing.T) {
	// only degraded is set: it must still be shorter than the default offline (300s)
	if _, _, p := ParseHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "400"})); len(p) != 1 {
		t.Fatalf("degraded 400 with default offline 300 should be refused once, got %v", p)
	}
	// only offline is set: it must be longer than the default degraded (60s)
	if _, _, p := ParseHeartbeatThresholds(env(map[string]string{EnvHeartbeatOfflineAfter: "45"})); len(p) != 1 {
		t.Fatalf("offline 45 with default degraded 60 should be refused once, got %v", p)
	}
}

func TestParseHeartbeatThresholds_RefusesEachBadValue(t *testing.T) {
	cases := []struct {
		name string
		kv   map[string]string
		want string
	}{
		{"not a number", map[string]string{EnvHeartbeatDegradedAfter: "soon"}, "whole number of seconds"},
		{"zero", map[string]string{EnvHeartbeatOfflineAfter: "0"}, "whole number of seconds"},
		{"negative", map[string]string{EnvHeartbeatDegradedAfter: "-5"}, "whole number of seconds"},
		{"fraction", map[string]string{EnvHeartbeatDegradedAfter: "1.5"}, "whole number of seconds"},
		{"degraded equals offline", map[string]string{EnvHeartbeatDegradedAfter: "100", EnvHeartbeatOfflineAfter: "100"}, "shorter than"},
		{"degraded above offline", map[string]string{EnvHeartbeatDegradedAfter: "200", EnvHeartbeatOfflineAfter: "100"}, "shorter than"},
		{"degraded at the heartbeat interval", map[string]string{EnvHeartbeatDegradedAfter: "10", EnvHeartbeatOfflineAfter: "100"}, "heartbeat interval"},
		{"degraded below the heartbeat interval", map[string]string{EnvHeartbeatDegradedAfter: "5", EnvHeartbeatOfflineAfter: "100"}, "heartbeat interval"},
		{"offline over a day", map[string]string{EnvHeartbeatOfflineAfter: "86401"}, "86400"},
	}
	for _, c := range cases {
		_, _, problems := ParseHeartbeatThresholds(env(c.kv))
		if len(problems) == 0 || !strings.Contains(strings.Join(problems, "|"), c.want) {
			t.Errorf("%s: problems = %v, want one mentioning %q", c.name, problems, c.want)
		}
	}
}

func TestParseHeartbeatThresholds_AcceptsTheLimits(t *testing.T) {
	// just over the heartbeat interval, and exactly 24 hours, are allowed
	if _, _, p := ParseHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "11", EnvHeartbeatOfflineAfter: "86400"})); len(p) != 0 {
		t.Fatalf("limits refused: %v", p)
	}
}

func TestConfigureHeartbeatThresholds_SetsThemAndAFailureChangesNothing(t *testing.T) {
	d0, o0 := HeartbeatDegradedAfter, HeartbeatOfflineAfter
	t.Cleanup(func() { HeartbeatDegradedAfter, HeartbeatOfflineAfter = d0, o0 })

	if err := ConfigureHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "20", EnvHeartbeatOfflineAfter: "60"})); err != nil {
		t.Fatal(err)
	}
	if HeartbeatDegradedAfter != 20*time.Second || HeartbeatOfflineAfter != 60*time.Second {
		t.Fatalf("not applied: %v %v", HeartbeatDegradedAfter, HeartbeatOfflineAfter)
	}
	if err := ConfigureHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "500"})); err == nil {
		t.Fatal("a bad setting was accepted")
	}
	if HeartbeatDegradedAfter != 20*time.Second || HeartbeatOfflineAfter != 60*time.Second {
		t.Fatalf("a failed configure changed the thresholds: %v %v", HeartbeatDegradedAfter, HeartbeatOfflineAfter)
	}
}

func TestConfiguredThresholdsDriveTheVerdict(t *testing.T) {
	d0, o0 := HeartbeatDegradedAfter, HeartbeatOfflineAfter
	t.Cleanup(func() { HeartbeatDegradedAfter, HeartbeatOfflineAfter = d0, o0 })
	now := time.Now()
	inst := ComponentInstance{LastSeenAt: now.Add(-45 * time.Second)}

	if v, _ := InstanceHealth(inst, now, HeartbeatDegradedAfter, HeartbeatOfflineAfter); v != "HEALTHY" {
		t.Fatalf("45s old with the 60s default should be HEALTHY, got %s", v)
	}
	if err := ConfigureHeartbeatThresholds(env(map[string]string{EnvHeartbeatDegradedAfter: "20", EnvHeartbeatOfflineAfter: "40"})); err != nil {
		t.Fatal(err)
	}
	if v, _ := InstanceHealth(inst, now, HeartbeatDegradedAfter, HeartbeatOfflineAfter); v != "OFFLINE" {
		t.Fatalf("45s old with offline=40s should be OFFLINE, got %s", v)
	}
}

func TestInstanceUptime(t *testing.T) {
	now := time.Date(2026, 10, 11, 12, 0, 0, 0, time.UTC)
	start := now.Add(-2 * time.Hour)

	running := ComponentInstance{StartedAt: start, LastSeenAt: now.Add(-5 * time.Second)}
	if got := InstanceUptime(running, "HEALTHY", now); got != 2*time.Hour {
		t.Errorf("running: %v, want 2h (it grows with the clock)", got)
	}

	// crashed: last heard from 30 minutes ago -> up for 1h30m, NOT 2h
	crashed := ComponentInstance{StartedAt: start, LastSeenAt: now.Add(-30 * time.Minute)}
	if got := InstanceUptime(crashed, "OFFLINE", now); got != 90*time.Minute {
		t.Errorf("crashed: %v, want 1h30m (up until last heard from)", got)
	}

	// stopped on purpose at 11:00, last heartbeat just before -> up for 1h from 10:00
	stopped := ComponentInstance{StartedAt: start, LastSeenAt: now.Add(-61 * time.Minute), StoppedAt: now.Add(-60 * time.Minute)}
	if got := InstanceUptime(stopped, "OFFLINE", now); got != 2*time.Hour-time.Hour {
		t.Errorf("stopped: %v, want 1h (up until it stopped)", got)
	}

	// degraded still counts to now
	if got := InstanceUptime(ComponentInstance{StartedAt: start, LastSeenAt: now.Add(-90 * time.Second)}, "DEGRADED", now); got != 2*time.Hour {
		t.Errorf("degraded: %v, want 2h", got)
	}

	// registered 2h ago and never heard from: no evidence of any uptime; registered 5s ago it is simply starting up
	if got := InstanceUptime(ComponentInstance{StartedAt: start}, "UNKNOWN", now); got != 0 {
		t.Errorf("never heard from, registered long ago: %v, want 0", got)
	}
	if got := InstanceUptime(ComponentInstance{StartedAt: now.Add(-5 * time.Second)}, "UNKNOWN", now); got != 5*time.Second {
		t.Errorf("just registered: %v, want 5s", got)
	}
	if got := InstanceUptime(ComponentInstance{}, "UNKNOWN", now); got != 0 {
		t.Errorf("no start time: %v, want 0", got)
	}
	// an end before the start never gives a negative uptime
	if got := InstanceUptime(ComponentInstance{StartedAt: now, LastSeenAt: now.Add(-time.Minute)}, "OFFLINE", now); got != 0 {
		t.Errorf("end before start: %v, want 0", got)
	}
}
