package models

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"regexp"
)

// PRD s9 Job Identity: how a run came to exist, and which job it is an instance of.
const (
	TriggerAPI      = "API"      // POST /tasks
	TriggerSchedule = "SCHEDULE" // produced by a recurring schedule
	TriggerRetry    = "RETRY"    // a policy retry of a failed run
	TriggerRerun    = "RERUN"    // an operator re-ran a finished run

	AdhocDefinitionPrefix = "adhoc:"
)

// KnownTrigger reports whether t is one of the four trigger types.
func KnownTrigger(t string) bool {
	switch t {
	case TriggerAPI, TriggerSchedule, TriggerRetry, TriggerRerun:
		return true
	}
	return false
}

// JobDefinitionFor is the single rule for a run's job_definition_id (PRD s9). There is no job-definition table: the id is a stable
// KEY that every run of "the same job" shares.
//   - a scheduled run: its schedule id
//   - a retry or a rerun: the id of the run it came from (inherited), so a chain never changes definition even though a retry's
//     task type is reset by the retry path
//   - anything else (an API submission): "adhoc:<task type>"
//
// scheduleID and inherited are only read for the trigger that uses them; with nothing to use it falls back to adhoc:<task type>.
func JobDefinitionFor(trigger, scheduleID, taskType, inherited string) string {
	switch trigger {
	case TriggerSchedule:
		if scheduleID != "" {
			return scheduleID
		}
	case TriggerRetry, TriggerRerun:
		if inherited != "" {
			return inherited
		}
	}
	return AdhocDefinitionPrefix + taskType
}

// JobMetadata is the caller's descriptive key/value text on a job (PRD s10.1). Every value is PII-scanned (source JOB_METADATA)
// before the run is stored. It is stored as JSON in one column.
type JobMetadata map[string]string

func (m JobMetadata) Value() (driver.Value, error) {
	if m == nil {
		return nil, nil
	}
	b, err := json.Marshal(map[string]string(m))
	return string(b), err
}

func (m *JobMetadata) Scan(src interface{}) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		*m = nil
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("job metadata: cannot read a %T", src)
	}
	if len(raw) == 0 {
		*m = nil
		return nil
	}
	var out map[string]string
	if err := json.Unmarshal(raw, &out); err != nil {
		return err
	}
	*m = out
	return nil
}

// ExecutionConfig (PRD s10.1) is a run's OWN overrides of its monitoring limits (PRD s24). A nil field means "use the job type's
// value". Monitoring only: nothing here stops the run.
type ExecutionConfig struct {
	ExpectedDurationSeconds *int `json:"expected_duration_seconds,omitempty"`
	WarningAfterSeconds     *int `json:"warning_after_seconds,omitempty"`
	TimeoutSeconds          *int `json:"timeout_seconds,omitempty"`
}

func (c ExecutionConfig) Value() (driver.Value, error) {
	b, err := json.Marshal(c)
	return string(b), err
}

func (c *ExecutionConfig) Scan(src interface{}) error {
	var raw []byte
	switch v := src.(type) {
	case nil:
		*c = ExecutionConfig{}
		return nil
	case string:
		raw = []byte(v)
	case []byte:
		raw = v
	default:
		return fmt.Errorf("execution config: cannot read a %T", src)
	}
	if len(raw) == 0 {
		*c = ExecutionConfig{}
		return nil
	}
	return json.Unmarshal(raw, c)
}

// Metadata limits (PRD s10.1: a size-capped object).
const (
	MetadataMaxKeys       = 20
	MetadataMaxKeyLength  = 64
	MetadataMaxValueRunes = 256
)

var metadataKeyPattern = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

// ValidateMetadata returns every reason the metadata is not acceptable. Keys are identifiers, never scanned, so they are held to a
// strict pattern: free text (and so PII) can only go in a VALUE, which is scanned.
func ValidateMetadata(m JobMetadata) []string {
	var problems []string
	if len(m) > MetadataMaxKeys {
		problems = append(problems, fmt.Sprintf("metadata: at most %d keys, got %d", MetadataMaxKeys, len(m)))
	}
	for k, v := range m {
		if len(k) == 0 || len(k) > MetadataMaxKeyLength || !metadataKeyPattern.MatchString(k) {
			problems = append(problems, fmt.Sprintf("metadata: key %q must be 1-%d characters of letters, digits, _ . -", k, MetadataMaxKeyLength))
		}
		if n := len([]rune(v)); n > MetadataMaxValueRunes {
			problems = append(problems, fmt.Sprintf("metadata: value of %q is %d characters, the limit is %d", k, n, MetadataMaxValueRunes))
		}
	}
	return problems
}
