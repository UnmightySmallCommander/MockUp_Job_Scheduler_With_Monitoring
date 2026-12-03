package taskservice

import (
	"testing"

	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
)

// RFC-006 s18 (PRD 9): PII_STORE_RAW_VALUES=false means the platform keeps only the keyed fingerprint.
func TestRawValues_SwitchDecidesWhetherTheVaultIsWritten(t *testing.T) {
	useTestPolicy(t, testPolicy(emailRule("REDACT")))
	t.Cleanup(func() { _ = pii.ConfigureRawSettings(func(string) string { return "" }) })
	task := models.Task{TaskName: "n", TaskType: "Dummy", Payload: `{"e":"a@example.com"}`}

	on := create(t, task)
	if n := vaultRows(t, on.JobId); n != 1 {
		t.Fatalf("default: the encrypted value is vaulted, found %d rows", n)
	}

	if err := pii.ConfigureRawSettings(func(k string) string {
		if k == "PII_STORE_RAW_VALUES" {
			return "false"
		}
		return ""
	}); err != nil {
		t.Fatal(err)
	}
	off := create(t, task)
	if n := vaultRows(t, off.JobId); n != 0 {
		t.Fatalf("PII_STORE_RAW_VALUES=false: nothing is vaulted, found %d rows", n)
	}
	recs := recordsFor(t, off.JobId)
	if len(recs) != 1 || recs[0].FingerprintValue == "" {
		t.Fatalf("the fingerprint is still recorded: %+v", recs)
	}
}

func TestRawValues_MetadataValuesFollowTheSwitchToo(t *testing.T) {
	useTestPolicy(t, testPolicy(emailRule("REDACT")))
	t.Cleanup(func() { _ = pii.ConfigureRawSettings(func(string) string { return "" }) })
	if err := pii.ConfigureRawSettings(func(k string) string {
		if k == "PII_STORE_RAW_VALUES" {
			return "false"
		}
		return ""
	}); err != nil {
		t.Fatal(err)
	}
	got := create(t, models.Task{TaskName: "n", TaskType: "Dummy", Payload: `{}`, Metadata: map[string]string{"owner": "a@example.com"}})
	if n := vaultRows(t, got.JobId); n != 0 {
		t.Fatalf("a metadata value must not be vaulted either, found %d rows", n)
	}
}

func TestFingerprintKeyVersion_IsStoredOnEveryFinding(t *testing.T) {
	useTestPolicy(t, testPolicy(emailRule("REDACT")))
	t.Cleanup(func() { _ = pii.ConfigureRawSettings(func(string) string { return "" }) })
	if err := pii.ConfigureRawSettings(func(k string) string {
		if k == "PII_FINGERPRINT_KEY_VERSION" {
			return "2025-rotation"
		}
		return ""
	}); err != nil {
		t.Fatal(err)
	}
	got := create(t, models.Task{TaskName: "n", TaskType: "Dummy", Payload: `{"e":"a@example.com"}`})
	recs := recordsFor(t, got.JobId)
	if len(recs) != 1 || recs[0].FingerprintKeyVersion != "2025-rotation" {
		t.Fatalf("the finding must carry the key version in force: %+v", recs)
	}
}
