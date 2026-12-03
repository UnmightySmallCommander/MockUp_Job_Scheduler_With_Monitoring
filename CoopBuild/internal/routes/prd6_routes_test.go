package routes

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"MTL_Scheduler_PII_Test/internal/auth"
)

// PRD 6: the new read routes exist and are guarded. Artifacts (log text) need the logs scope; attempts, one component and the Prometheus
// text need the read scope.
func TestPRD6Routes_AreGuardedByScope(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(cfg, []byte(`[
	  {"name":"nobody","key":"k-none","scopes":["pii.policy.read"]},
	  {"name":"reader","key":"k-read","scopes":["job.read"]},
	  {"name":"logs","key":"k-logs","scopes":["job.read","job.logs.read"]}]`), 0o644)
	if err := auth.LoadPrincipals(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := SetupRouter(ctx)
	do := func(path, key string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}
	for _, tt := range []struct {
		name, path, key string
		want            int
	}{
		{"artifacts without a key", "/runs/x/artifacts", "", http.StatusForbidden},
		{"artifacts with only job.read", "/runs/x/artifacts", "k-read", http.StatusForbidden},
		{"artifacts with the logs scope reaches the handler", "/runs/x/artifacts", "k-logs", http.StatusNotFound},
		{"attempts without a scope", "/runs/x/attempts", "k-none", http.StatusForbidden},
		{"attempts with job.read reaches the handler", "/runs/x/attempts", "k-read", http.StatusNotFound},
		{"component without a scope", "/components/x", "k-none", http.StatusForbidden},
		{"component with job.read reaches the handler", "/components/x", "k-read", http.StatusNotFound},
		{"prometheus without a scope", "/metrics/prometheus", "k-none", http.StatusForbidden},
		{"prometheus with job.read", "/metrics/prometheus", "k-read", http.StatusOK},
	} {
		if got := do(tt.path, tt.key); got != tt.want {
			t.Errorf("%s: got %d want %d", tt.name, got, tt.want)
		}
	}
}
