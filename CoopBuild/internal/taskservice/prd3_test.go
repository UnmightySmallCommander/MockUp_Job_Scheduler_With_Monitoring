package taskservice

// PRD Batch 3: job identity (s9), submission (s10.1), on real Postgres.

import (
	"context"
	"strings"
	"testing"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

func intp(n int) *int { return &n }

func TestCreateTask_APIRunsGetTheirIdentity(t *testing.T) {
	useTestPolicy(t, testPolicy())
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`})
	if got.TriggerType != models.TriggerAPI || got.JobDefinitionId != "adhoc:report" {
		t.Fatalf("an API run is trigger API, definition adhoc:<type>; got %q / %q", got.TriggerType, got.JobDefinitionId)
	}
	var stored models.Task
	database.DB.Where("job_id = ?", got.JobId).First(&stored)
	if stored.TriggerType != models.TriggerAPI || stored.JobDefinitionId != "adhoc:report" {
		t.Fatalf("the STORED run must carry them too, got %q / %q", stored.TriggerType, stored.JobDefinitionId)
	}
}

func TestCreateTask_NeverTrustsACallersDefinitionIdOrUnknownTrigger(t *testing.T) {
	useTestPolicy(t, testPolicy())
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`, TriggerType: "HACK", JobDefinitionId: "adhoc:somethingelse"})
	if got.TriggerType != models.TriggerAPI || got.JobDefinitionId != "adhoc:report" {
		t.Fatalf("an unknown trigger becomes API and a caller's definition id is ignored; got %q / %q", got.TriggerType, got.JobDefinitionId)
	}
}

func TestCreateTask_ScheduledRunsAreKeyedByTheirSchedule(t *testing.T) {
	useTestPolicy(t, testPolicy())
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`, TriggerType: models.TriggerSchedule, ScheduleId: "sched-prd3"})
	if got.TriggerType != models.TriggerSchedule || got.JobDefinitionId != "sched-prd3" {
		t.Fatalf("a scheduled run's definition is its schedule id; got %q / %q", got.TriggerType, got.JobDefinitionId)
	}
}

func TestRerunTask_IsTriggerRerunAndKeepsTheDefinitionMetadataAndLimits(t *testing.T) {
	useTestPolicy(t, testPolicy())
	// a SCHEDULED source, so its definition id (the schedule id) differs from what its task type alone would give (adhoc:report)
	src := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`, TriggerType: models.TriggerSchedule, ScheduleId: "sched-prd3-rerun",
		Metadata: models.JobMetadata{"customer": "c-1"}, ExecutionConfig: &models.ExecutionConfig{TimeoutSeconds: intp(30)}})
	if src.JobDefinitionId != "sched-prd3-rerun" {
		t.Fatalf("setup: the source's definition is its schedule id, got %q", src.JobDefinitionId)
	}
	database.DB.Model(&models.Task{}).Where("job_id = ?", src.JobId).Update("status", "Completed")

	rerun, err := RerunTask(context.Background(), src.JobId)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		database.DB.Unscoped().Where("job_id = ?", rerun.JobId).Delete(&models.Task{})
		database.DB.Unscoped().Where("job_id = ?", rerun.JobId).Delete(&models.EventEnvelope{})
		database.DB.Unscoped().Where("execution_chain_id = ?", rerun.ExecutionChainId).Delete(&models.ExecutionChain{})
	})
	if rerun.TriggerType != models.TriggerRerun {
		t.Errorf("a rerun is trigger RERUN, got %q", rerun.TriggerType)
	}
	if rerun.JobDefinitionId != src.JobDefinitionId {
		t.Errorf("a rerun is the same job: definition %q, want %q", rerun.JobDefinitionId, src.JobDefinitionId)
	}
	var stored models.Task
	database.DB.Where("job_id = ?", rerun.JobId).First(&stored)
	if stored.Metadata["customer"] != "c-1" || stored.ExecutionConfig == nil || stored.ExecutionConfig.TimeoutSeconds == nil || *stored.ExecutionConfig.TimeoutSeconds != 30 {
		t.Errorf("a rerun keeps its metadata and limit overrides, got %+v / %+v", stored.Metadata, stored.ExecutionConfig)
	}
}

// ---------------------------------------------------------------------------
// metadata
// ---------------------------------------------------------------------------

func TestCreateTask_ScansEveryMetadataValueAndStoresTheSanitizedOnes(t *testing.T) {
	useTestPolicy(t, testPolicy(standardRules()...))
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`,
		Metadata: models.JobMetadata{"contact": "jane.doe@example.com", "note": "plain text", "other": "bob.smith@example.org"}})

	var stored models.Task
	database.DB.Where("job_id = ?", got.JobId).First(&stored)
	if stored.Metadata["contact"] != "ja******@example.com" || stored.Metadata["other"] != "bo*******@example.org" {
		t.Fatalf("emails in metadata values must be masked in what is STORED, got %+v", stored.Metadata)
	}
	if stored.Metadata["note"] != "plain text" {
		t.Fatalf("a clean value is untouched, got %q", stored.Metadata["note"])
	}
	if strings.Contains(stored.Metadata["contact"], "jane.doe") {
		t.Fatal("the raw value must not be stored on the run")
	}

	recs := recordsFor(t, got.JobId)
	if len(recs) != 2 {
		t.Fatalf("one finding per email, got %d: %+v", len(recs), recs)
	}
	paths := map[string]bool{}
	for _, r := range recs {
		if r.Source != "JOB_METADATA" {
			t.Errorf("source must be JOB_METADATA, got %q", r.Source)
		}
		paths[r.FieldPath] = true
	}
	if !paths["metadata.contact"] || !paths["metadata.other"] {
		t.Errorf("each finding names its field path metadata.<key>, got %v", paths)
	}
	// the two findings of one type must not collide on index
	if recs[0].Index == recs[1].Index {
		t.Errorf("finding indexes must be distinct, both are %d", recs[0].Index)
	}
	var vault []models.PIIVault
	database.DB.Where("job_id = ?", got.JobId).Find(&vault)
	if len(vault) != 2 {
		t.Errorf("both raw values are vaulted, got %d", len(vault))
	}
}

func TestCreateTask_MetadataFindingsAreIndexedInKeyOrder(t *testing.T) {
	useTestPolicy(t, testPolicy(standardRules()...))
	md := models.JobMetadata{}
	keys := []string{"a1", "b2", "c3", "d4", "e5", "f6", "g7", "h8"}
	for i := len(keys) - 1; i >= 0; i-- { // inserted in REVERSE, so map iteration order can never happen to equal key order
		md[keys[i]] = keys[i] + ".person@example.com"
	}
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`, Metadata: md})
	byPath := map[string]int{}
	for _, r := range recordsFor(t, got.JobId) {
		byPath[r.FieldPath] = r.Index
	}
	for i, k := range keys {
		if byPath["metadata."+k] != i+1 {
			t.Fatalf("finding for %q must have index %d (keys are scanned in order, so indexes are the same every time), got %v", k, i+1, byPath)
		}
	}
}

func TestCreateTask_ABlockRuleOnMetadataBlocksTheRun(t *testing.T) {
	rules := []models.PolicyRule{{ID: "meta-block", Priority: 100,
		Match:  models.MatchConditions{Sources: []string{"JOB_METADATA"}, PIITypes: []string{"Email"}},
		Action: models.PolicyAction{Type: "BLOCK"}}}
	useTestPolicy(t, testPolicy(rules...))
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`, Metadata: models.JobMetadata{"contact": "jane.doe@example.com"}})
	if got.Status != "Blocked" {
		t.Fatalf("a BLOCK rule hitting a metadata value must block the run, status %q", got.Status)
	}
	var stored models.Task
	database.DB.Where("job_id = ?", got.JobId).First(&stored)
	if strings.Contains(stored.Metadata["contact"], "@example.com") && strings.Contains(stored.Metadata["contact"], "jane") {
		t.Fatalf("a blocked value is stored redacted, got %q", stored.Metadata["contact"])
	}
}

func TestCreateTask_NoMetadataStaysNoMetadata(t *testing.T) {
	useTestPolicy(t, testPolicy(standardRules()...))
	got := create(t, models.Task{TaskName: "n", TaskType: "report", Payload: `{}`})
	var stored models.Task
	database.DB.Where("job_id = ?", got.JobId).First(&stored)
	if len(stored.Metadata) != 0 || stored.ExecutionConfig != nil {
		t.Fatalf("a run submitted without them has none, got %+v / %+v", stored.Metadata, stored.ExecutionConfig)
	}
}

// ---------------------------------------------------------------------------
// validation
// ---------------------------------------------------------------------------

func TestValidateSubmission(t *testing.T) {
	if p := ValidateSubmission(models.Task{TaskType: "x"}); len(p) != 0 {
		t.Fatalf("a plain submission is valid: %v", p)
	}
	if p := ValidateSubmission(models.Task{TaskType: "x", Queue: "tasks:stream"}); len(p) != 0 {
		t.Fatalf("the real queue is valid: %v", p)
	}
	cases := []struct {
		name string
		task models.Task
		want string
	}{
		{"unknown queue", models.Task{TaskType: "x", Queue: "billing"}, `queue "billing" does not exist`},
		{"bad metadata key", models.Task{TaskType: "x", Metadata: models.JobMetadata{"a b": "v"}}, "metadata: key"},
		{"negative limit", models.Task{TaskType: "x", ExecutionConfig: &models.ExecutionConfig{TimeoutSeconds: intp(-1)}}, "must be a positive"},
		{"warning not below timeout", models.Task{TaskType: "x", ExecutionConfig: &models.ExecutionConfig{WarningAfterSeconds: intp(60), TimeoutSeconds: intp(60)}}, "must be less than timeout_seconds"},
		{"warning with no timeout anywhere", models.Task{TaskType: "x", ExecutionConfig: &models.ExecutionConfig{WarningAfterSeconds: intp(60)}}, "needs a timeout_seconds"},
	}
	for _, c := range cases {
		if got := strings.Join(ValidateSubmission(c.task), "\n"); !strings.Contains(got, c.want) {
			t.Errorf("%s: want a problem containing %q, got %q", c.name, c.want, got)
		}
	}
	// every problem at once
	all := ValidateSubmission(models.Task{TaskType: "x", Queue: "nope", Metadata: models.JobMetadata{"a b": "v"}, ExecutionConfig: &models.ExecutionConfig{TimeoutSeconds: intp(0)}})
	if len(all) != 3 {
		t.Errorf("a submission with three problems reports all three, got %v", all)
	}
}
