package taskservice

// Batch 5 (5A): what happens to a task's payload when a finding cannot be applied. Pure: no database.

import (
	"encoding/json"
	"strconv"
	"testing"

	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
)

// b5Transform is the transformation CreateTask_Direct's scan loop would build for one REDACT finding: the
// [Type-Index] placeholder, the leaf the offsets belong to, and the text that must be sitting there.
func b5Transform(path, match string, start, index int) pii.Transformation {
	return pii.Transformation{
		Start:       start,
		End:         start + len(match),
		Replacement: "[Email-" + strconv.Itoa(index) + "]",
		FieldPath:   path,
		Expect:      match,
	}
}

func TestRewritePayloadJSON_AppliesAFindingThatMatches(t *testing.T) {
	task := models.Task{Payload: `["jane@example.com"]`}
	if !rewritePayloadJSON(&task, []pii.Transformation{b5Transform("[0]", "jane@example.com", 0, 1)}) {
		t.Fatal("expected success")
	}
	if task.Payload != `["[Email-1]"]` {
		t.Fatalf("payload = %s", task.Payload)
	}
}

func TestRewritePayloadJSON_WithholdsThePayloadWhenAFindingCannotBeApplied(t *testing.T) {
	task := models.Task{Payload: `{"a":"jane@example.com"}`}

	if rewritePayloadJSON(&task, []pii.Transformation{b5Transform("no.such.path", "jane@example.com", 0, 1)}) {
		t.Fatal("a finding that matches no string must fail the rewrite")
	}
	if task.Payload != payloadWithheld {
		t.Fatalf("the raw payload must not be kept: %s", task.Payload)
	}
	if !json.Valid([]byte(task.Payload)) {
		t.Fatal("the placeholder must itself be valid JSON")
	}
}
