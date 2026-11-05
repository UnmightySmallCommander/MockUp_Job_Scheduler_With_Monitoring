package models

import (
	"strings"
	"testing"
)

func TestJobDefinitionFor(t *testing.T) {
	tests := []struct {
		name                                   string
		trigger, schedule, taskType, inherited string
		want                                   string
	}{
		{"api submission is adhoc by type", TriggerAPI, "", "report", "", "adhoc:report"},
		{"api ignores an inherited id", TriggerAPI, "", "report", "sched-9", "adhoc:report"},
		{"api ignores a schedule id", TriggerAPI, "sched-1", "report", "", "adhoc:report"},
		{"scheduled run is its schedule id", TriggerSchedule, "sched-1", "report", "", "sched-1"},
		{"scheduled run with no schedule id falls back", TriggerSchedule, "", "report", "", "adhoc:report"},
		{"retry inherits its parent's definition even though its type was reset", TriggerRetry, "", "Default", "adhoc:report", "adhoc:report"},
		{"rerun inherits", TriggerRerun, "", "report", "sched-1", "sched-1"},
		{"retry of an old run with nothing to inherit falls back to its type", TriggerRetry, "", "report", "", "adhoc:report"},
		{"unknown trigger is treated as adhoc", "WHATEVER", "sched-1", "report", "x", "adhoc:report"},
	}
	for _, tt := range tests {
		if got := JobDefinitionFor(tt.trigger, tt.schedule, tt.taskType, tt.inherited); got != tt.want {
			t.Errorf("%s: got %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestKnownTrigger(t *testing.T) {
	for _, ok := range []string{"API", "SCHEDULE", "RETRY", "RERUN"} {
		if !KnownTrigger(ok) {
			t.Errorf("%s must be known", ok)
		}
	}
	for _, bad := range []string{"", "api", "MANUAL", "SCHEDULE "} {
		if KnownTrigger(bad) {
			t.Errorf("%q must not be known", bad)
		}
	}
}

func TestValidateMetadata(t *testing.T) {
	if p := ValidateMetadata(JobMetadata{"customer.id": "c-1", "env_name": "prod", "a-b": "x"}); len(p) != 0 {
		t.Fatalf("good metadata rejected: %v", p)
	}
	if p := ValidateMetadata(nil); len(p) != 0 {
		t.Fatalf("no metadata is fine: %v", p)
	}
	many := JobMetadata{}
	for i := 0; i < MetadataMaxKeys+1; i++ {
		many[strings.Repeat("k", 1)+string(rune('a'+i))] = "v"
	}
	cases := []struct {
		name string
		m    JobMetadata
		want string
	}{
		{"too many keys", many, "at most"},
		{"key with a space (free text)", JobMetadata{"jane doe": "v"}, "must be 1-"},
		{"key with an @", JobMetadata{"jane@example.com": "v"}, "must be 1-"},
		{"empty key", JobMetadata{"": "v"}, "must be 1-"},
		{"key too long", JobMetadata{strings.Repeat("k", MetadataMaxKeyLength+1): "v"}, "must be 1-"},
		{"value too long", JobMetadata{"k": strings.Repeat("v", MetadataMaxValueRunes+1)}, "the limit is"},
	}
	for _, c := range cases {
		got := strings.Join(ValidateMetadata(c.m), "\n")
		if !strings.Contains(got, c.want) {
			t.Errorf("%s: want a problem containing %q, got %q", c.name, c.want, got)
		}
	}
	// the length limit counts characters, not bytes
	if p := ValidateMetadata(JobMetadata{"k": strings.Repeat("é", MetadataMaxValueRunes)}); len(p) != 0 {
		t.Errorf("256 two-byte characters are 256 characters, got %v", p)
	}
}

func TestNormalizeErrorCode(t *testing.T) {
	tests := []struct{ code, category, want string }{
		{"payment_declined", FailureDependencyError, "PAYMENT_DECLINED"},
		{"  E.404-x  ", FailureApplicationError, "E.404-X"},
		{"", FailureTimeout, "TIMEOUT"},
		{"", "", "UNKNOWN"},
		{"card 4111 1111 1111 1111 declined", FailureInvalidInput, "INVALID_INPUT"}, // free text is dropped, never stored
		{"jane@example.com", FailureApplicationError, "APPLICATION_ERROR"},
		{strings.Repeat("A", 65), FailureApplicationError, "APPLICATION_ERROR"},
		{strings.Repeat("A", 64), FailureApplicationError, strings.Repeat("A", 64)},
	}
	for _, tt := range tests {
		if got := NormalizeErrorCode(tt.code, tt.category); got != tt.want {
			t.Errorf("NormalizeErrorCode(%q, %q) = %q, want %q", tt.code, tt.category, got, tt.want)
		}
	}
}

func TestJobMetadataAndExecutionConfig_RoundTripThroughTheDatabaseColumn(t *testing.T) {
	m := JobMetadata{"a": "1", "b": "two"}
	v, err := m.Value()
	if err != nil {
		t.Fatal(err)
	}
	var back JobMetadata
	if err := back.Scan(v); err != nil || back["a"] != "1" || back["b"] != "two" || len(back) != 2 {
		t.Fatalf("metadata round trip: %v %v", back, err)
	}
	var none JobMetadata
	if err := none.Scan(nil); err != nil || none != nil {
		t.Fatalf("NULL scans to nil: %v %v", none, err)
	}
	if v, _ := JobMetadata(nil).Value(); v != nil {
		t.Fatalf("nil metadata is stored as NULL, got %v", v)
	}

	ten := 10
	c := ExecutionConfig{TimeoutSeconds: &ten}
	cv, _ := c.Value()
	var cb ExecutionConfig
	if err := cb.Scan(cv); err != nil || cb.TimeoutSeconds == nil || *cb.TimeoutSeconds != 10 || cb.WarningAfterSeconds != nil {
		t.Fatalf("execution config round trip: %+v %v", cb, err)
	}
	if err := cb.Scan(12); err == nil {
		t.Fatal("a value of the wrong type must be an error, not silently ignored")
	}
}
