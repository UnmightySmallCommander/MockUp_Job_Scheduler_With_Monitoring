package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"MTL_Scheduler_PII_Test/internal/auth"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
)

// PRD 7: cancelling changes a run, so it needs the write scope (same as submit and rerun); the summary only reads.
func TestPRD7Routes_AreGuardedByScope(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(cfg, []byte(`[
	  {"name":"reader","key":"k-read","scopes":["job.read"]},
	  {"name":"writer","key":"k-write","scopes":["job.read","job.write"]}]`), 0o644)
	if err := auth.LoadPrincipals(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := SetupRouter(ctx)
	do := func(method, path, key string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, nil)
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}
	for _, tt := range []struct {
		name, method, path, key string
		want                    int
	}{
		{"cancel without a key", "POST", "/runs/x/cancel", "", http.StatusForbidden},
		{"cancel with only the read scope", "POST", "/runs/x/cancel", "k-read", http.StatusForbidden},
		{"cancel with the write scope reaches the handler", "POST", "/runs/x/cancel", "k-write", http.StatusNotFound},
		{"summary without a key", "GET", "/runs/x/summary", "", http.StatusForbidden},
		{"summary with the read scope reaches the handler", "GET", "/runs/x/summary", "k-read", http.StatusNotFound},
	} {
		if got := do(tt.method, tt.path, tt.key); got != tt.want {
			t.Errorf("%s: got %d want %d", tt.name, got, tt.want)
		}
	}
}

// The rerun route's parameter was renamed (:job_id -> :run_id) because gin refuses two names for one path position once the cancel route
// exists. This runs the REAL route end to end so a mismatch between route and handler cannot go unnoticed.
func TestRerunRoute_StillWorksAfterTheParameterRename(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(cfg, []byte(`[{"name":"writer","key":"k-write","scopes":["job.read","job.write"]}]`), 0o644)
	if err := auth.LoadPrincipals(cfg); err != nil {
		t.Fatal(err)
	}
	database.DB.AutoMigrate(&models.Task{}, &models.ExecutionChain{}, &models.EventEnvelope{}, &models.RunProjection{}, &models.PIIRecord{}, &models.AuditRecord{})
	src := models.Task{JobId: "rerun-src-prd7", TaskName: "n", TaskType: "Default", Payload: `{}`, Status: "Failed", ExecutionChainId: "rerun-src-prd7"}
	database.DB.Create(&src)
	t.Cleanup(func() {
		database.DB.Unscoped().Where("job_id = ? OR source_run_id = ?", src.JobId, src.JobId).Delete(&models.Task{})
	})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := SetupRouter(ctx)
	w := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/runs/"+src.JobId+"/rerun", nil)
	req.Header.Set("X-API-Key", "k-write")
	r.ServeHTTP(w, req)
	if w.Code != http.StatusCreated || !strings.Contains(w.Body.String(), `"source_run_id":"rerun-src-prd7"`) {
		t.Fatalf("%d %s", w.Code, w.Body.String())
	}
}
