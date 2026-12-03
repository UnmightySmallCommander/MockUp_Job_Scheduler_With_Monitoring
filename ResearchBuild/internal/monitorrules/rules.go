// Package monitorrules holds the per-job-type monitoring settings of PRD s24 (Timeout Monitoring), s22 (Stuck Job Detection) and
// s47 (Monitoring Rules): expected duration, warning threshold, timeout, stuck-after and allowed schedule delay.
//
// MONITORING ONLY. Nothing here ever stops a running handler. A run that passes its limits is flagged (annotations, alerts, the
// run screens); cancelling running code is a different and riskier feature that this system does not have.
//
// Precedence is per field: the job type's own value, else the default's, else "not set". "Not set" means the check falls back to
// what it did before this file existed (the RUN_SILENT_AFTER_SECONDS setting for stuck, five minutes for a missed schedule, and no
// duration check at all), so shipping an empty file changes nothing.
package monitorrules

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"sync/atomic"
	"time"
)

// Settings is one block of limits. A nil field is "not set at this level".
type Settings struct {
	ExpectedDurationSeconds     *int `json:"expected_duration_seconds,omitempty"`
	WarningAfterSeconds         *int `json:"warning_after_seconds,omitempty"`
	TimeoutSeconds              *int `json:"timeout_seconds,omitempty"`
	StuckAfterSeconds           *int `json:"stuck_after_seconds,omitempty"`
	AllowedScheduleDelaySeconds *int `json:"allowed_schedule_delay_seconds,omitempty"`
}

type Metadata struct {
	Name        string `json:"name"`
	Version     int    `json:"version"`
	Description string `json:"description,omitempty"`
}

type Spec struct {
	Defaults Settings            `json:"defaults"`
	JobTypes map[string]Settings `json:"job_types"`
}

type File struct {
	APIVersion string   `json:"apiVersion"`
	Kind       string   `json:"kind"`
	Metadata   Metadata `json:"metadata"`
	Spec       Spec     `json:"spec"`
}

// Effective is the resolved limit set for one job type; 0 means "not set".
type Effective struct {
	JobType                     string `json:"job_type"`
	ExpectedDurationSeconds     int    `json:"expected_duration_seconds"`
	WarningAfterSeconds         int    `json:"warning_after_seconds"`
	TimeoutSeconds              int    `json:"timeout_seconds"`
	StuckAfterSeconds           int    `json:"stuck_after_seconds"`
	AllowedScheduleDelaySeconds int    `json:"allowed_schedule_delay_seconds"`
	// Where each value came from: "job_type", "default" or "" (not set). Shown by the read route so nobody has to guess.
	Sources map[string]string `json:"sources"`
}

func pick(job, def *int) (int, string) {
	switch {
	case job != nil:
		return *job, "job_type"
	case def != nil:
		return *def, "default"
	}
	return 0, ""
}

// Resolve returns the effective limits for a job type: the job type's own value wins, field by field, over the default.
func Resolve(f File, jobType string) Effective {
	jt := f.Spec.JobTypes[jobType] // zero Settings (all nil) when the type has no block, including the empty type
	e := Effective{JobType: jobType, Sources: map[string]string{}}
	set := func(name string, job, def *int, dst *int) {
		v, src := pick(job, def)
		*dst = v
		e.Sources[name] = src
	}
	d := f.Spec.Defaults
	set("expected_duration_seconds", jt.ExpectedDurationSeconds, d.ExpectedDurationSeconds, &e.ExpectedDurationSeconds)
	set("warning_after_seconds", jt.WarningAfterSeconds, d.WarningAfterSeconds, &e.WarningAfterSeconds)
	set("timeout_seconds", jt.TimeoutSeconds, d.TimeoutSeconds, &e.TimeoutSeconds)
	set("stuck_after_seconds", jt.StuckAfterSeconds, d.StuckAfterSeconds, &e.StuckAfterSeconds)
	set("allowed_schedule_delay_seconds", jt.AllowedScheduleDelaySeconds, d.AllowedScheduleDelaySeconds, &e.AllowedScheduleDelaySeconds)
	return e
}

// Stage says where a run that has been executing for `elapsed` stands against its limits. Highest stage wins.
const (
	StageOK           = "OK"
	StagePastExpected = "PAST_EXPECTED"
	StageWarning      = "WARNING"
	StageTimedOut     = "TIMED_OUT"
)

// StageFor judges an elapsed execution time against the effective limits. A limit that is 0 (not set) never triggers.
// A limit is passed only when elapsed is STRICTLY greater than it, the same rule the stuck check uses.
func StageFor(e Effective, elapsed time.Duration) string {
	over := func(limit int) bool { return limit > 0 && elapsed > time.Duration(limit)*time.Second }
	switch {
	case over(e.TimeoutSeconds):
		return StageTimedOut
	case over(e.WarningAfterSeconds):
		return StageWarning
	case over(e.ExpectedDurationSeconds):
		return StagePastExpected
	}
	return StageOK
}

func checkBlock(label string, s Settings, problems *[]string) {
	for name, v := range map[string]*int{
		"expected_duration_seconds": s.ExpectedDurationSeconds, "warning_after_seconds": s.WarningAfterSeconds,
		"timeout_seconds": s.TimeoutSeconds, "stuck_after_seconds": s.StuckAfterSeconds,
		"allowed_schedule_delay_seconds": s.AllowedScheduleDelaySeconds,
	} {
		if v != nil && *v <= 0 {
			*problems = append(*problems, fmt.Sprintf("%s: %s must be a positive number of seconds, got %d", label, name, *v))
		}
	}
}

// Validate returns every reason the file could not be used, so one edit shows all of them. It checks each block alone AND the
// resolved result for each job type, because a default plus a job-type override can contradict each other (a job type that sets
// timeout 30 on top of a default warning of 60).
func Validate(f File) []string {
	var problems []string
	if f.Kind != "MonitoringRules" {
		problems = append(problems, fmt.Sprintf("kind must be MonitoringRules, got %q", f.Kind))
	}
	if f.Metadata.Version < 1 {
		problems = append(problems, "metadata.version must be 1 or higher")
	}
	checkBlock("defaults", f.Spec.Defaults, &problems)
	names := make([]string, 0, len(f.Spec.JobTypes))
	for name := range f.Spec.JobTypes {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if name == "" {
			problems = append(problems, "job_types: a job type name cannot be empty")
			continue
		}
		checkBlock("job_types."+name, f.Spec.JobTypes[name], &problems)
	}
	check := func(label string, e Effective) { problems = append(problems, ValidateEffective(label, e)...) }
	check("defaults", Resolve(File{Spec: Spec{Defaults: f.Spec.Defaults}}, ""))
	for _, name := range names {
		check("job_types."+name+" (with defaults)", Resolve(f, name))
	}
	return problems
}

// ValidateEffective returns the ways one resolved limit set contradicts itself (the label prefixes each message).
func ValidateEffective(label string, e Effective) []string {
	var problems []string
	if e.WarningAfterSeconds > 0 && e.TimeoutSeconds == 0 {
		problems = append(problems, fmt.Sprintf("%s: warning_after_seconds needs a timeout_seconds to be \"approaching\"", label))
	}
	if e.TimeoutSeconds > 0 && e.WarningAfterSeconds >= e.TimeoutSeconds {
		problems = append(problems, fmt.Sprintf("%s: warning_after_seconds (%d) must be less than timeout_seconds (%d)", label, e.WarningAfterSeconds, e.TimeoutSeconds))
	}
	if e.TimeoutSeconds > 0 && e.ExpectedDurationSeconds > e.TimeoutSeconds {
		problems = append(problems, fmt.Sprintf("%s: expected_duration_seconds (%d) cannot be more than timeout_seconds (%d)", label, e.ExpectedDurationSeconds, e.TimeoutSeconds))
	}
	return problems
}

// RunOverride is a run's own limits (PRD s10.1 execution_config); a nil field is not overridden.
type RunOverride struct {
	ExpectedDurationSeconds *int
	WarningAfterSeconds     *int
	TimeoutSeconds          *int
}

// ResolveForRun lays a run's own overrides over the file's limits for its job type: run, then job type, then default.
// A nil override is exactly Resolve.
func ResolveForRun(f File, jobType string, o *RunOverride) Effective {
	e := Resolve(f, jobType)
	if o == nil {
		return e
	}
	apply := func(name string, v *int, dst *int) {
		if v != nil {
			*dst = *v
			e.Sources[name] = "run"
		}
	}
	apply("expected_duration_seconds", o.ExpectedDurationSeconds, &e.ExpectedDurationSeconds)
	apply("warning_after_seconds", o.WarningAfterSeconds, &e.WarningAfterSeconds)
	apply("timeout_seconds", o.TimeoutSeconds, &e.TimeoutSeconds)
	return e
}

// ForRun is ResolveForRun under the active file.
func ForRun(jobType string, o *RunOverride) Effective { return ResolveForRun(Current(), jobType, o) }

// ValidateOverride returns every reason a run's own limits are not acceptable: each value positive, and the result (laid over the
// job type's limits under the active file) consistent. The check uses the file as it is now; a later reload that makes a stored
// override inconsistent does not break the run, the stage rule simply applies the ladder it is given.
func ValidateOverride(jobType string, o RunOverride) []string {
	var problems []string
	for name, v := range map[string]*int{"expected_duration_seconds": o.ExpectedDurationSeconds, "warning_after_seconds": o.WarningAfterSeconds, "timeout_seconds": o.TimeoutSeconds} {
		if v != nil && *v <= 0 {
			problems = append(problems, fmt.Sprintf("execution_config: %s must be a positive number of seconds, got %d", name, *v))
		}
	}
	if len(problems) > 0 {
		return problems
	}
	return ValidateEffective("execution_config (with the limits for its job type)", ForRun(jobType, &o))
}

// Parse reads a file's bytes. Unknown fields are an error: a misspelt setting would otherwise be ignored without a word.
func Parse(data []byte) (File, error) {
	var f File
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		return File{}, err
	}
	if problems := Validate(f); len(problems) > 0 {
		return File{}, fmt.Errorf("monitoring rules validation failed:\n%s", joinLines(problems))
	}
	return f, nil
}

func joinLines(lines []string) string {
	out := ""
	for i, l := range lines {
		if i > 0 {
			out += "\n"
		}
		out += l
	}
	return out
}

func Load(path string) (File, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return File{}, err
	}
	return Parse(data)
}

var active atomic.Pointer[File]

// Activate loads the file and makes it the one the sweeps read. A file that fails validation changes nothing.
func Activate(path string) (File, error) {
	f, err := Load(path)
	if err != nil {
		return File{}, err
	}
	active.Store(&f)
	return f, nil
}

// Current is the active file; before any Activate it is an empty one (nothing set, so every check behaves as it always did).
func Current() File {
	if f := active.Load(); f != nil {
		return *f
	}
	return File{Kind: "MonitoringRules", Metadata: Metadata{Name: "built-in", Version: 1}}
}

// Set replaces the active file (tests and the loader only).
func Set(f File) { active.Store(&f) }

// For is the effective limits of a job type under the active file.
func For(jobType string) Effective { return Resolve(Current(), jobType) }
