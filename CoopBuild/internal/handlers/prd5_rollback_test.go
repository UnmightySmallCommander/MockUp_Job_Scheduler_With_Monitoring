package handlers

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"

	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
)

// PRD 5 (RFC-006 §16): POST /pii/policy/rollback activates a stored immutable revision as a new activation.

// policyText returns a valid policy file whose spec differs by `marker` (so each has its own checksum) and its checksum.
func policyText(t *testing.T, marker string) (string, string) {
	t.Helper()
	var p models.PIIPolicy
	p.APIVersion, p.Kind = "monitoring.job/v1alpha1", "PIIPolicy"
	p.Metadata.Name, p.Metadata.Version = "rollback-test-"+marker, 1
	p.Spec.EvaluationMode = "FIRST_MATCH"
	p.Spec.Defaults.Action, p.Spec.Defaults.OnScanError = "OBSERVE", "FAIL_OPEN"
	p.Spec.Detectors = []models.DetectorDefinition{{ID: "d-" + marker, PIIType: "Phone", Type: "REGEX", Enabled: true, Pattern: `\d{3}-\d{3}-\d{4}`, MinimumConfidence: 1, Version: marker}}
	p.Spec.Rules = []models.PolicyRule{{ID: "r", Priority: 1, Match: models.MatchConditions{Sources: []string{"JOB_PAYLOAD"}, PIITypes: []string{"Phone"}}, Action: models.PolicyAction{Type: "REDACT"}}}
	spec, _ := json.Marshal(p.Spec)
	sum := sha256.Sum256(spec)
	p.Metadata.Checksum = hex.EncodeToString(sum[:])
	out, _ := json.MarshalIndent(p, "", "  ")
	return string(out), p.Metadata.Checksum
}

// rollbackEnv points the policy path at a temp file, migrates the tables, and restores everything after the test.
func rollbackEnv(t *testing.T) (path string, router *gin.Engine) {
	t.Helper()
	database.DB.AutoMigrate(&models.PolicyActivation{}, &models.PolicyRevision{})
	dir := t.TempDir()
	path = filepath.Join(dir, "default.json")

	prevPath, prevPolicy := pii.DefaultPolicyPath, pii.LoadedPolicy.Load()
	pii.DefaultPolicyPath = path
	t.Cleanup(func() {
		pii.DefaultPolicyPath = prevPath
		pii.LoadedPolicy.Store(prevPolicy)
	})

	router = gin.New()
	router.POST("/pii/policy/rollback", PostRollbackPolicy)
	router.GET("/pii/policy/revisions", GetPolicyRevisions)
	return path, router
}

func activateText(t *testing.T, path, text, checksum string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := pii.ActivatePolicy(context.Background(), path, "TEST", "test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		database.DB.Unscoped().Where("checksum = ?", checksum).Delete(&models.PolicyRevision{})
		database.DB.Unscoped().Where("checksum = ?", checksum).Delete(&models.PolicyActivation{})
	})
}

func postRollback(router *gin.Engine, body string) *httptest.ResponseRecorder {
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/pii/policy/rollback", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(w, req)
	return w
}

func activationCount() int64 {
	var n int64
	database.DB.Model(&models.PolicyActivation{}).Count(&n)
	return n
}

func TestRollback_PutsAStoredRevisionBackAsANewActivation(t *testing.T) {
	path, router := rollbackEnv(t)
	textA, sumA := policyText(t, "a")
	textB, sumB := policyText(t, "b")
	activateText(t, path, textA, sumA)
	activateText(t, path, textB, sumB)
	if got := pii.GetLoadedPolicy().Metadata.Checksum; got != sumB {
		t.Fatalf("setup: active %s, want B", got)
	}

	before := activationCount()
	w := postRollback(router, `{"checksum":"`+sumA+`"}`)
	if w.Code != http.StatusOK {
		t.Fatalf("status %d: %s", w.Code, w.Body)
	}

	if got := pii.GetLoadedPolicy().Metadata.Checksum; got != sumA {
		t.Fatalf("active policy is %s, want A (%s)", got, sumA)
	}
	if onDisk, _ := os.ReadFile(path); string(onDisk) != textA {
		t.Fatalf("the policy file was not rewritten to A, so a restart would undo the rollback")
	}
	if d := pii.CheckPolicyDrift(path); d.Drifted {
		t.Fatalf("file and active policy differ after a rollback: %+v", d)
	}
	if activationCount() != before+1 {
		t.Fatalf("a rollback is a NEW activation row; had %d, now %d", before, activationCount())
	}
	var last models.PolicyActivation
	database.DB.Order("id DESC").First(&last)
	if last.Trigger != "ROLLBACK" || last.Result != "SUCCESS" || last.Checksum != sumA {
		t.Fatalf("history must say ROLLBACK to A: %+v", last)
	}

	// B is still there to roll forward to: nothing was deleted or rewritten
	if w := postRollback(router, `{"checksum":"`+sumB+`"}`); w.Code != http.StatusOK || pii.GetLoadedPolicy().Metadata.Checksum != sumB {
		t.Fatalf("rolling forward to B failed: %d %s", w.Code, w.Body)
	}
}

func TestRollback_ARestartOrReloadKeepsTheRolledBackPolicy(t *testing.T) {
	path, router := rollbackEnv(t)
	textA, sumA := policyText(t, "a")
	textB, sumB := policyText(t, "b")
	activateText(t, path, textA, sumA)
	activateText(t, path, textB, sumB)

	postRollback(router, `{"checksum":"`+sumA+`"}`)
	// what main does on startup, and what POST /pii/policy/reload does
	if _, err := pii.ActivatePolicy(context.Background(), path, "STARTUP", "system"); err != nil {
		t.Fatal(err)
	}
	if got := pii.GetLoadedPolicy().Metadata.Checksum; got != sumA {
		t.Fatalf("after a restart the policy is %s, want the rolled-back A", got)
	}
}

func TestRollback_RefusesWhatItCannotDoAndChangesNothing(t *testing.T) {
	path, router := rollbackEnv(t)
	textA, sumA := policyText(t, "a")
	activateText(t, path, textA, sumA)

	// a stored revision whose text no longer passes validation (here: a spec edited after it was checksummed)
	bad := strings.Replace(textA, `"Enabled": true`, `"Enabled": false`, 1)
	badSum := strings.Repeat("b", 64)
	database.DB.Create(&models.PolicyRevision{PolicyName: "bad", PolicyVersion: 1, Checksum: badSum, Body: bad})
	t.Cleanup(func() { database.DB.Unscoped().Where("checksum = ?", badSum).Delete(&models.PolicyRevision{}) })

	if bad == textA {
		t.Fatal("setup: the corrupted text must differ from the good one")
	}
	// a revision whose text is a valid policy but is filed under another policy's checksum
	mislabeled := strings.Repeat("c", 64)
	otherText, _ := policyText(t, "z")
	database.DB.Create(&models.PolicyRevision{PolicyName: "mislabeled", PolicyVersion: 1, Checksum: mislabeled, Body: otherText})
	t.Cleanup(func() { database.DB.Unscoped().Where("checksum = ?", mislabeled).Delete(&models.PolicyRevision{}) })

	for _, tt := range []struct {
		name, body string
		want       int
	}{
		{"a revision whose text is not the policy it is filed under", `{"checksum":"` + mislabeled + `"}`, http.StatusUnprocessableEntity},
		{"not json", `nope`, http.StatusBadRequest},
		{"missing checksum", `{}`, http.StatusBadRequest},
		{"not a checksum", `{"checksum":"../../etc/passwd"}`, http.StatusBadRequest},
		{"too short to be a checksum", `{"checksum":"abc"}`, http.StatusBadRequest},
		{"uppercase hex is not what we store", `{"checksum":"` + strings.ToUpper(sumA) + `"}`, http.StatusBadRequest},
		{"unknown revision", `{"checksum":"` + strings.Repeat("a", 64) + `"}`, http.StatusNotFound},
		{"already the active policy", `{"checksum":"` + sumA + `"}`, http.StatusConflict},
		{"a stored revision that fails today's validation", `{"checksum":"` + badSum + `"}`, http.StatusUnprocessableEntity},
	} {
		t.Run(tt.name, func(t *testing.T) {
			before := activationCount()
			w := postRollback(router, tt.body)
			if w.Code != tt.want {
				t.Fatalf("status %d (%s), want %d", w.Code, w.Body, tt.want)
			}
			if activationCount() != before {
				t.Fatal("a refused rollback must not write an activation")
			}
			if pii.GetLoadedPolicy().Metadata.Checksum != sumA {
				t.Fatal("a refused rollback must not change the active policy")
			}
			if onDisk, _ := os.ReadFile(path); string(onDisk) != textA {
				t.Fatal("a refused rollback must not touch the policy file")
			}
		})
	}
}

func TestRevisions_AreStoredOnceAndListedWithTheActiveOneMarked(t *testing.T) {
	path, router := rollbackEnv(t)
	textA, sumA := policyText(t, "a")
	textB, sumB := policyText(t, "b")
	activateText(t, path, textA, sumA)
	activateText(t, path, textB, sumB)
	activateText(t, path, textB, sumB) // the same spec again: still one revision

	var n int64
	database.DB.Model(&models.PolicyRevision{}).Where("checksum IN ?", []string{sumA, sumB}).Count(&n)
	if n != 2 {
		t.Fatalf("%d revisions for 2 distinct specs", n)
	}

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pii/policy/revisions", nil))
	var body struct {
		Revisions []struct {
			Checksum string `json:"checksum"`
			Active   bool   `json:"active"`
		} `json:"revisions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	active := map[string]bool{}
	for _, r := range body.Revisions {
		active[r.Checksum] = r.Active
	}
	if v, ok := active[sumB]; !ok || !v {
		t.Fatalf("B is active and must be marked: %v", active)
	}
	if v, ok := active[sumA]; !ok || v {
		t.Fatalf("A is listed and not active: %v", active)
	}
	if strings.Contains(w.Body.String(), "rollback-test-") && strings.Contains(w.Body.String(), `"Body"`) || strings.Contains(w.Body.String(), "pattern") {
		t.Fatalf("the list must not include revision bodies: %s", w.Body)
	}
}

func TestRevisions_AreImmutable(t *testing.T) {
	path, _ := rollbackEnv(t)
	textA, sumA := policyText(t, "a")
	// the same spec (so the same checksum) with a different metadata version: metadata is not part of the checksum
	textA2 := strings.Replace(textA, `"Version": 1`, `"Version": 2`, 1)
	if textA2 == textA {
		t.Fatal("setup: the second text must differ")
	}
	activateText(t, path, textA, sumA)
	activateText(t, path, textA2, sumA)

	var rev models.PolicyRevision
	if err := database.DB.Where("checksum = ?", sumA).First(&rev).Error; err != nil {
		t.Fatal(err)
	}
	if rev.Body != textA || rev.PolicyVersion != 1 {
		t.Fatalf("a stored revision must never be overwritten by a later activation of the same spec: %+v", rev)
	}
}

func TestDetectorVersion_ReachesTheDetectorsAndFindingsAPIs(t *testing.T) {
	// detectors: the loaded policy is policies/default.json (see TestMain)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/pii/policy/detectors", nil)
	GetPolicyDetectors(c)
	var d struct {
		Detectors []struct {
			ID      string `json:"id"`
			Version string `json:"version"`
		} `json:"detectors"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &d); err != nil {
		t.Fatal(err)
	}
	versions := map[string]string{}
	for _, x := range d.Detectors {
		versions[x.ID] = x.Version
	}
	if versions["builtin-passport"] != "1" || versions["builtin-ssn"] != "1" {
		t.Fatalf("detector versions = %v", versions)
	}

	// findings
	database.DB.AutoMigrate(&models.PIIRecord{})
	job := "prd5-ver-job"
	database.DB.Create(&models.PIIRecord{JobID: job, Type: "Passport", DetectorID: "builtin-passport", DetectorVersion: "1", Source: "JOB_PAYLOAD"})
	t.Cleanup(func() { database.DB.Unscoped().Where("job_id = ?", job).Delete(&models.PIIRecord{}) })

	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/pii/findings?pii_type=Passport&limit=50", nil)
	SearchPII(c)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"detector_version":"1"`) {
		t.Fatalf("status %d, the finding must carry detector_version: %s", w.Code, w.Body)
	}
}

func TestActivePolicy_ReportsItsLastActivation(t *testing.T) {
	path, router := rollbackEnv(t)
	router.GET("/pii/policy", GetActivePolicy)
	textA, sumA := policyText(t, "a")
	textB, sumB := policyText(t, "b")
	activateText(t, path, textA, sumA)
	activateText(t, path, textB, sumB)
	postRollback(router, `{"checksum":"`+sumA+`"}`)

	w := httptest.NewRecorder()
	router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/pii/policy", nil))
	var body struct {
		Checksum       string `json:"checksum"`
		LastActivation struct {
			Trigger  string `json:"Trigger"`
			Checksum string `json:"Checksum"`
		} `json:"last_activation"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatal(err)
	}
	if body.LastActivation.Trigger != "ROLLBACK" || body.LastActivation.Checksum != sumA || body.Checksum != sumA {
		t.Fatalf("last_activation must be the rollback to A: %+v (active %s)", body.LastActivation, body.Checksum)
	}
}
