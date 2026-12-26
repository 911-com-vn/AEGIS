package router

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
)

type failingRunStore struct {
	cluster.RunStore
	err error
}

func (f failingRunStore) ListAll() ([]cluster.RunRecord, error) { return nil, f.err }

func TestRunsEndpointsReturn500OnStoreError(t *testing.T) {
	store := failingRunStore{err: errors.New(`column "started_by" does not exist`)}
	idp := auth.NewMockProvider([]byte("runs-err-secret-32-bytes-long!!!"), "iss", "aud")
	app := fiber.New()
	ledger := &principalTestLedger{}
	api := NewAPIGroup(app, idp, ledger)
	RegisterRoutes(app, api, nil, nil, nil, idp, ledger, nil, nil, nil, nil, store)

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	for _, path := range []string{"/api/v1/runs", "/api/v1/runs?limit=10", "/api/v1/runs/search?q=test", "/admin/api/runs"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s: %v", path, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("%s: expected 500 on RunStore.ListAll error, got %d", path, resp.StatusCode)
		}
	}
}
