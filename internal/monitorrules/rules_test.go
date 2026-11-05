package monitorrules

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func i(n int) *int { return &n }

func TestResolve_JobTypeBeatsDefaultFieldByField(t *testing.T) {
	f := File{Spec: Spec{
		Defaults: Settings{TimeoutSeconds: i(600), StuckAfterSeconds: i(60), ExpectedDurationSeconds: i(100)},
		JobTypes: map[string]Settings{"report": {TimeoutSeconds: i(1800), AllowedScheduleDelaySeconds: i(30)}},
	}}
	got := Resolve(f, "report")
	if got.TimeoutSeconds != 1800 || got.Sources["timeout_seconds"] != "job_type" {
		t.Errorf("the job type's own timeout must win, got %d from %q", got.TimeoutSeconds, got.Sources["timeout_seconds"])
	}
	if got.StuckAfterSeconds != 60 || got.Sources["stuck_after_seconds"] != "default" {
		t.Errorf("a field the job type leaves out must fall back to the default, got %d from %q", got.StuckAfterSeconds, got.Sources["stuck_after_seconds"])
	}
	if got.AllowedScheduleDelaySeconds != 30 {
		t.Errorf("a field only the job type sets must apply, got %d", got.AllowedScheduleDelaySeconds)
	}
	if got.WarningAfterSeconds != 0 || got.Sources["warning_after_seconds"] != "" {
		t.Errorf("a field set nowhere is 0 / unset, got %d from %q", got.WarningAfterSeconds, got.Sources["warning_after_seconds"])
	}
	other := Resolve(f, "unknown-type")
	if other.TimeoutSeconds != 600 {
		t.Errorf("a job type with no block gets the defaults, got %d", other.TimeoutSeconds)
	}
	if Resolve(f, "").TimeoutSeconds != 600 {
		t.Error("the empty job type gets the defaults")
	}
}

func TestStageFor_LimitIsPassedOnlyWhenStrictlyExceeded(t *testing.T) {
	e := Effective{ExpectedDurationSeconds: 30, WarningAfterSeconds: 60, TimeoutSeconds: 90}
	tests := []struct {
		elapsed time.Duration
		want    string
	}{
		{29 * time.Second, StageOK},
		{30 * time.Second, StageOK}, // exactly at the limit is not past it
		{31 * time.Second, StagePastExpected},
		{60 * time.Second, StagePastExpected},
		{61 * time.Second, StageWarning},
		{90 * time.Second, StageWarning},
		{91 * time.Second, StageTimedOut},
	}
	for _, tt := range tests {
		if got := StageFor(e, tt.elapsed); got != tt.want {
			t.Errorf("elapsed %v: stage %s, want %s", tt.elapsed, got, tt.want)
		}
	}
	if got := StageFor(Effective{}, 24*time.Hour); got != StageOK {
		t.Errorf("no limits set must never trigger, got %s", got)
	}
}

func valid() File {
	return File{Kind: "MonitoringRules", Metadata: Metadata{Name: "t", Version: 1}, Spec: Spec{JobTypes: map[string]Settings{}}}
}

func TestValidate(t *testing.T) {
	if p := Validate(valid()); len(p) != 0 {
		t.Fatalf("an empty file must be valid: %v", p)
	}
	cases := []struct {
		name   string
		mutate func(*File)
		expect string
	}{
		{"zero seconds", func(f *File) { f.Spec.Defaults.TimeoutSeconds = i(0) }, "must be a positive"},
		{"negative seconds", func(f *File) { f.Spec.JobTypes["x"] = Settings{StuckAfterSeconds: i(-5)} }, "must be a positive"},
		{"warning not below timeout", func(f *File) { f.Spec.Defaults = Settings{WarningAfterSeconds: i(60), TimeoutSeconds: i(60)} }, "must be less than timeout_seconds"},
		{"expected above timeout", func(f *File) { f.Spec.Defaults = Settings{ExpectedDurationSeconds: i(100), TimeoutSeconds: i(60)} }, "cannot be more than timeout_seconds"},
		{"warning with no timeout", func(f *File) { f.Spec.Defaults = Settings{WarningAfterSeconds: i(60)} }, "needs a timeout_seconds"},
		{"override contradicts the default", func(f *File) {
			f.Spec.Defaults = Settings{WarningAfterSeconds: i(60), TimeoutSeconds: i(600)}
			f.Spec.JobTypes["quick"] = Settings{TimeoutSeconds: i(30)}
		}, "job_types.quick (with defaults)"},
		{"empty job type name", func(f *File) { f.Spec.JobTypes[""] = Settings{TimeoutSeconds: i(10)} }, "cannot be empty"},
		{"wrong kind", func(f *File) { f.Kind = "Other" }, "kind must be MonitoringRules"},
		{"no version", func(f *File) { f.Metadata.Version = 0 }, "version"},
	}
	for _, c := range cases {
		f := valid()
		c.mutate(&f)
		problems := strings.Join(Validate(f), "\n")
		if !strings.Contains(problems, c.expect) {
			t.Errorf("%s: want a problem containing %q, got %q", c.name, c.expect, problems)
		}
	}
}

func TestParse_RejectsAMisspeltSettingInsteadOfIgnoringIt(t *testing.T) {
	bad := `{"kind":"MonitoringRules","metadata":{"name":"t","version":1},"spec":{"defaults":{"timeout_secs":10},"job_types":{}}}`
	if _, err := Parse([]byte(bad)); err == nil {
		t.Fatal("an unknown field must be an error, otherwise a typo silently disables a limit")
	}
	good := `{"kind":"MonitoringRules","metadata":{"name":"t","version":1},"spec":{"defaults":{"timeout_seconds":10},"job_types":{}}}`
	if _, err := Parse([]byte(good)); err != nil {
		t.Fatalf("a good file must parse: %v", err)
	}
}

func TestActivate_ABadFileChangesNothing(t *testing.T) {
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		os.WriteFile(p, []byte(body), 0o600)
		return p
	}
	prev := Current()
	t.Cleanup(func() { Set(prev) })

	if _, err := Activate(write("good.json", `{"kind":"MonitoringRules","metadata":{"name":"t","version":7},"spec":{"defaults":{"timeout_seconds":10},"job_types":{}}}`)); err != nil {
		t.Fatal(err)
	}
	if For("any").TimeoutSeconds != 10 {
		t.Fatal("the good file must be active")
	}
	if _, err := Activate(write("bad.json", `{"kind":"MonitoringRules","metadata":{"name":"t","version":8},"spec":{"defaults":{"timeout_seconds":-1},"job_types":{}}}`)); err == nil {
		t.Fatal("a file with a negative limit must be rejected")
	}
	if For("any").TimeoutSeconds != 10 || Current().Metadata.Version != 7 {
		t.Fatal("a rejected file must leave the active one in place")
	}
}

func TestTheShippedFileIsValidAndChangesNothing(t *testing.T) {
	f, err := Load("rules.json")
	if err != nil {
		t.Fatalf("the shipped file must load: %v", err)
	}
	e := Resolve(f, "anything")
	if e.ExpectedDurationSeconds+e.WarningAfterSeconds+e.TimeoutSeconds+e.StuckAfterSeconds+e.AllowedScheduleDelaySeconds != 0 {
		t.Fatalf("the shipped file must set nothing, so behaviour is unchanged until the owner chooses limits: %+v", e)
	}
}

func TestResolveForRun_RunBeatsJobTypeBeatsDefault(t *testing.T) {
	f := File{Spec: Spec{
		Defaults: Settings{TimeoutSeconds: i(600), ExpectedDurationSeconds: i(100)},
		JobTypes: map[string]Settings{"report": {TimeoutSeconds: i(300)}},
	}}
	got := ResolveForRun(f, "report", &RunOverride{TimeoutSeconds: i(30)})
	if got.TimeoutSeconds != 30 || got.Sources["timeout_seconds"] != "run" {
		t.Errorf("the run's own timeout must win, got %d from %q", got.TimeoutSeconds, got.Sources["timeout_seconds"])
	}
	if got.ExpectedDurationSeconds != 100 || got.Sources["expected_duration_seconds"] != "default" {
		t.Errorf("a field the run leaves out falls back, got %d from %q", got.ExpectedDurationSeconds, got.Sources["expected_duration_seconds"])
	}
	if same := ResolveForRun(f, "report", nil); same.TimeoutSeconds != 300 || same.Sources["timeout_seconds"] != "job_type" {
		t.Errorf("no override is exactly Resolve, got %d from %q", same.TimeoutSeconds, same.Sources["timeout_seconds"])
	}
	if empty := ResolveForRun(f, "report", &RunOverride{}); empty.TimeoutSeconds != 300 {
		t.Errorf("an empty override changes nothing, got %d", empty.TimeoutSeconds)
	}
}

func TestValidateOverride(t *testing.T) {
	prev := Current()
	t.Cleanup(func() { Set(prev) })
	Set(File{Kind: "MonitoringRules", Metadata: Metadata{Version: 1}, Spec: Spec{JobTypes: map[string]Settings{"report": {WarningAfterSeconds: i(60), TimeoutSeconds: i(600)}}}})

	if p := ValidateOverride("report", RunOverride{TimeoutSeconds: i(900)}); len(p) != 0 {
		t.Errorf("a longer timeout over a consistent type is fine: %v", p)
	}
	if p := strings.Join(ValidateOverride("report", RunOverride{TimeoutSeconds: i(30)}), "\n"); !strings.Contains(p, "must be less than timeout_seconds") {
		t.Errorf("a run timeout below its type's warning contradicts it, got %q", p)
	}
	if p := strings.Join(ValidateOverride("report", RunOverride{ExpectedDurationSeconds: i(0)}), "\n"); !strings.Contains(p, "must be a positive") {
		t.Errorf("zero is rejected, got %q", p)
	}
	if p := ValidateOverride("other", RunOverride{WarningAfterSeconds: i(10)}); len(p) != 1 || !strings.Contains(p[0], "needs a timeout_seconds") {
		t.Errorf("a warning with no timeout anywhere is rejected, got %v", p)
	}
}
