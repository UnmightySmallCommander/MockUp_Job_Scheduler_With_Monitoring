package routes

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/joho/godotenv"

	"MTL_Scheduler_PII_Test/internal/auth"
	"MTL_Scheduler_PII_Test/internal/database"
	"MTL_Scheduler_PII_Test/internal/models"
	"MTL_Scheduler_PII_Test/internal/pii"
)

func TestMain(m *testing.M) {
	godotenv.Load("../../.env")
	database.ConnectDatabase()
	database.DB.AutoMigrate(&models.PolicyActivation{}, &models.PolicyRevision{})
	pii.LoadedPolicy.Store(&models.PIIPolicy{})
	gin.SetMode(gin.TestMode)
	os.Exit(m.Run())
}

// PRD 5: the rollback route is real, guarded by the same scope as reload, and the revisions list is guarded by the read scope.
func TestPolicyRollbackRoutes_AreGuardedByScope(t *testing.T) {
	cfg := filepath.Join(t.TempDir(), "p.json")
	os.WriteFile(cfg, []byte(`[
	  {"name":"reader","key":"k-read","scopes":["pii.policy.read"]},
	  {"name":"activator","key":"k-act","scopes":["pii.policy.read","pii.policy.activate"]}]`), 0o644)
	if err := auth.LoadPrincipals(cfg); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	r := SetupRouter(ctx)

	do := func(method, path, key, body string) int {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		if key != "" {
			req.Header.Set("X-API-Key", key)
		}
		r.ServeHTTP(w, req)
		return w.Code
	}

	for _, tt := range []struct {
		name, method, path, key, body string
		want                          int
	}{
		{"rollback without a key", "POST", "/pii/policy/rollback", "", `{}`, http.StatusForbidden},
		{"rollback with only the read scope", "POST", "/pii/policy/rollback", "k-read", `{}`, http.StatusForbidden},
		{"rollback with the activate scope reaches the handler", "POST", "/pii/policy/rollback", "k-act", `{}`, http.StatusBadRequest},
		{"revisions without a key", "GET", "/pii/policy/revisions", "", "", http.StatusForbidden},
		{"revisions with the read scope", "GET", "/pii/policy/revisions", "k-read", "", http.StatusOK},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := do(tt.method, tt.path, tt.key, tt.body); got != tt.want {
				t.Fatalf("status %d, want %d", got, tt.want)
			}
		})
	}
}
