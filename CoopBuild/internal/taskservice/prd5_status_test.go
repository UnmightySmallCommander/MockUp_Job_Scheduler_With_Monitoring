package taskservice

import (
	"strings"
	"testing"

	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 5 (RFC-006 §24): the scan status says what the policy DID. DETECTED = found and left alone, TRANSFORMED = REDACT or MASK applied,
// BLOCKED = a BLOCK rule matched.

func emailRule(action string) models.PolicyRule {
	return models.PolicyRule{ID: "email-" + action, Priority: 100,
		Match:  models.MatchConditions{Sources: []string{"JOB_PAYLOAD", "JOB_METADATA"}, PIITypes: []string{"Email"}},
		Action: models.PolicyAction{Type: action}}
}

func TestScanStatus_SaysWhatThePolicyDid(t *testing.T) {
	for _, tt := range []struct {
		name string
		rule models.PolicyRule
		task models.Task
		want string
	}{
		{"nothing found", emailRule("REDACT"), models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"b"}`}, "CLEAN"},
		{"found and only observed", emailRule("OBSERVE"), models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`}, "DETECTED"},
		{"redacted", emailRule("REDACT"), models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`}, "TRANSFORMED"},
		{"masked", models.PolicyRule{ID: "m", Priority: 100, Match: models.MatchConditions{Sources: []string{"JOB_PAYLOAD"}, PIITypes: []string{"Email"}},
			Action: models.PolicyAction{Type: "MASK", Mask: models.MaskConfig{Strategy: "FULL", MaskCharacter: "*"}}},
			models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`}, "TRANSFORMED"},
		{"blocked", emailRule("BLOCK"), models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`}, "BLOCKED"},
		{"observed in the payload, redacted in the metadata", models.PolicyRule{ID: "r", Priority: 100, Match: models.MatchConditions{Sources: []string{"JOB_METADATA"}, PIITypes: []string{"Email"}},
			Action: models.PolicyAction{Type: "REDACT"}},
			models.Task{TaskName: "for x@example.com", TaskType: "D", Payload: `{"a":"y@example.com"}`}, "TRANSFORMED"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			useTestPolicy(t, testPolicy(tt.rule))
			got := create(t, tt.task)
			if got.ScanStatus != tt.want {
				t.Fatalf("ScanStatus = %q, want %q", got.ScanStatus, tt.want)
			}
			if (tt.want == "BLOCKED") != (got.Status == "Blocked") {
				t.Fatalf("task status %q does not agree with scan status %q", got.Status, got.ScanStatus)
			}
		})
	}
}

func TestScanStatus_AFailedScanOutranksABlock(t *testing.T) {
	p := testPolicy(emailRule("BLOCK"))
	p.Spec.Detectors = append(p.Spec.Detectors, models.DetectorDefinition{ID: "broken", PIIType: "X", Type: "REGEX", Enabled: true, Pattern: "("})
	useTestPolicy(t, p)
	got := create(t, models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`})
	if got.ScanStatus != "SCAN_ERROR" {
		t.Fatalf("ScanStatus = %q, want SCAN_ERROR: a scan that could not be trusted must not read as a clean block", got.ScanStatus)
	}
}

func TestDetectorVersion_IsRecordedOnTheFinding(t *testing.T) {
	p := testPolicy(emailRule("REDACT"))
	p.Spec.Detectors[1].Version = "3"
	useTestPolicy(t, p)

	got := create(t, models.Task{TaskName: "n", TaskType: "D", Payload: `{"a":"x@example.com"}`})
	recs := recordsFor(t, got.JobId)
	if len(recs) != 1 || recs[0].DetectorID != "t-email" || recs[0].DetectorVersion != "3" {
		t.Fatalf("the finding must carry its detector's version: %+v", recs)
	}
}

func TestPRD5_ThaiIDAndFieldNamesNeverReachThePayload(t *testing.T) {
	p := testPolicy()
	p.Spec.Detectors = []models.DetectorDefinition{
		{ID: "nid", PIIType: "NationalId", Type: "REGEX", Enabled: true, Pattern: `\b\d{13}\b`, Validator: "THAI_NATIONAL_ID", Version: "1"},
		{ID: "name", PIIType: "PersonName", Type: "FIELD_NAME", Enabled: true, FieldNames: []string{"fullName"}, Version: "2"},
	}
	p.Spec.Rules = []models.PolicyRule{{ID: "r", Priority: 100,
		Match:  models.MatchConditions{Sources: []string{"JOB_PAYLOAD"}, PIITypes: []string{"NationalId", "PersonName"}},
		Action: models.PolicyAction{Type: "REDACT"}}}
	useTestPolicy(t, p)

	got := create(t, models.Task{TaskName: "n", TaskType: "D",
		Payload: `{"id":"1101700230708","order":"1101700230705","fullName":"Somchai Jaidee","title":"keep"}`})

	for _, raw := range []string{"1101700230708", "Somchai"} {
		if strings.Contains(got.Payload, raw) {
			t.Fatalf("%q reached the stored payload: %s", raw, got.Payload)
		}
	}
	if !strings.Contains(got.Payload, "1101700230705") || !strings.Contains(got.Payload, `"title":"keep"`) {
		t.Fatalf("a number that fails the checksum, and other fields, must be kept: %s", got.Payload)
	}
	versions := map[string]string{}
	for _, r := range recordsFor(t, got.JobId) {
		versions[r.DetectorID] = r.DetectorVersion
	}
	if versions["nid"] != "1" || versions["name"] != "2" || len(versions) != 2 {
		t.Fatalf("records = %v", versions)
	}
}
