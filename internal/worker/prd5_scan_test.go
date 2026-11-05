package worker

import (
	"context"
	"testing"
	"time"

	"github.com/oklog/ulid/v2"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 5 (RFC-006 §24): artifact scan statuses and the SCANNING state.

func scanArtifact(t *testing.T, rule models.PolicyRule, body string) models.ExecutionArtifact {
	t.Helper()
	p := artifactPolicy()
	p.Spec.Rules = []models.PolicyRule{rule}
	useTestPolicy(t, p)
	jobID := ulid.Make().String()
	cleanupJob(t, jobID)
	a, err := ScanAndPersistArtifact(context.Background(), jobID, "att-"+jobID, "JOB_RESULT", body, "T", "q")
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func artifactRule(action string) models.PolicyRule {
	return models.PolicyRule{ID: "r-" + action, Priority: 100,
		Match:  models.MatchConditions{Sources: []string{"JOB_RESULT"}, PIITypes: []string{"Phone"}},
		Action: models.PolicyAction{Type: action, Mask: models.MaskConfig{Strategy: "FULL", MaskCharacter: "*"}}}
}

func TestArtifactScanStatus_SaysWhatThePolicyDid(t *testing.T) {
	for _, tt := range []struct {
		name, action, body, want string
	}{
		{"nothing found", "REDACT", "all fine", "CLEAN"},
		{"found, only observed", "OBSERVE", "call 555-123-4567", "DETECTED"},
		{"redacted", "REDACT", "call 555-123-4567", "TRANSFORMED"},
		{"blocked after the run: stored redacted", "BLOCK", "call 555-123-4567", "BLOCKED"},
		{"masked", "MASK", "call 555-123-4567", "TRANSFORMED"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a := scanArtifact(t, artifactRule(tt.action), tt.body)
			if a.ScanStatus != tt.want {
				t.Fatalf("status %q, want %q", a.ScanStatus, tt.want)
			}
			var stored models.ExecutionArtifact
			database.DB.First(&stored, a.ID)
			if stored.ScanStatus != tt.want {
				t.Fatalf("stored status %q, want %q: the SCANNING row must be updated, not left behind", stored.ScanStatus, tt.want)
			}
			if tt.want == "BLOCKED" && (stored.SanitizedBody == "" || stored.Withheld) {
				t.Fatalf("a BLOCK after the run stores the output redacted: %+v", stored)
			}
		})
	}
}

func TestArtifactScan_TheRowIsScanningWhileTheScanRuns(t *testing.T) {
	p := artifactPolicy()
	p.Spec.Rules = []models.PolicyRule{artifactRule("REDACT")}
	useTestPolicy(t, p)
	jobID := ulid.Make().String()
	cleanupJob(t, jobID)

	var seen []models.ExecutionArtifact
	scanStageHook = func() { seen = artifactsFor(t, jobID) }
	defer func() { scanStageHook = nil }()

	if _, err := ScanAndPersistArtifact(context.Background(), jobID, "att", "JOB_RESULT", "call 555-123-4567", "T", "q"); err != nil {
		t.Fatal(err)
	}
	if len(seen) != 1 || seen[0].ScanStatus != "SCANNING" || seen[0].SanitizedBody != "" {
		t.Fatalf("during the scan the row must exist, say SCANNING and hold no body: %+v", seen)
	}
	if rows := artifactsFor(t, jobID); len(rows) != 1 {
		t.Fatalf("one artifact, one row (the SCANNING row is finished, not duplicated): %d rows", len(rows))
	}
}

func TestStaleScans_AreFailedAndFreshOnesAreLeftAlone(t *testing.T) {
	jobID := ulid.Make().String()
	cleanupJob(t, jobID)
	old := models.ExecutionArtifact{JobID: jobID, Source: "JOB_RESULT", ScanStatus: "SCANNING", ProducedAt: time.Now().UTC().Add(-time.Hour)}
	fresh := models.ExecutionArtifact{JobID: jobID, Source: "ERROR_MESSAGE", ScanStatus: "SCANNING", ProducedAt: time.Now().UTC()}
	done := models.ExecutionArtifact{JobID: jobID, Source: "STRUCTURED_LOG", ScanStatus: "CLEAN", ProducedAt: time.Now().UTC().Add(-time.Hour)}
	database.DB.Create(&old)
	database.DB.Create(&fresh)
	database.DB.Create(&done)

	n, err := failStaleScans(context.Background(), time.Now().UTC().Add(-StaleScanAfter), "job_id = ?", jobID)
	if err != nil || n != 1 {
		t.Fatalf("failed %d rows (err %v), want exactly the old SCANNING one", n, err)
	}
	got := map[string]models.ExecutionArtifact{}
	for _, r := range artifactsFor(t, jobID) {
		got[r.Source] = r
	}
	if got["JOB_RESULT"].ScanStatus != "SCAN_ERROR" || !got["JOB_RESULT"].Withheld {
		t.Fatalf("a scan that never finished must read SCAN_ERROR and withheld: %+v", got["JOB_RESULT"])
	}
	if got["ERROR_MESSAGE"].ScanStatus != "SCANNING" {
		t.Fatalf("a scan that may still be running is left alone: %+v", got["ERROR_MESSAGE"])
	}
	if got["STRUCTURED_LOG"].ScanStatus != "CLEAN" {
		t.Fatalf("a finished scan is never touched: %+v", got["STRUCTURED_LOG"])
	}
}

func TestArtifactFindings_CarryTheDetectorVersion(t *testing.T) {
	p := artifactPolicy()
	p.Spec.Detectors[0].Version = "9"
	p.Spec.Rules = []models.PolicyRule{artifactRule("REDACT")}
	useTestPolicy(t, p)
	jobID := ulid.Make().String()
	cleanupJob(t, jobID)
	if _, err := ScanAndPersistArtifact(context.Background(), jobID, "att", "JOB_RESULT", "call 555-123-4567", "T", "q"); err != nil {
		t.Fatal(err)
	}
	var recs []models.PIIRecord
	database.DB.Where("job_id = ?", jobID).Find(&recs)
	if len(recs) != 1 || recs[0].DetectorVersion != "9" {
		t.Fatalf("records: %+v", recs)
	}
}

func TestRetentionSweep_AlsoFailsStaleScans(t *testing.T) {
	// the sweep loop runs whether or not any retention setting is on, so a dead worker's SCANNING row is always cleaned up
	jobID := ulid.Make().String()
	cleanupJob(t, jobID)
	database.DB.Create(&models.ExecutionArtifact{JobID: jobID, Source: "JOB_RESULT", ScanStatus: "SCANNING", ProducedAt: time.Now().UTC().Add(-time.Hour)})

	pruneExpiredPIIWith(context.Background(), jobID)

	if rows := artifactsFor(t, jobID); len(rows) != 1 || rows[0].ScanStatus != "SCAN_ERROR" {
		t.Fatalf("the sweep must fail a stale SCANNING row: %+v", rows)
	}
}
