package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/identity"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
)

func TestF12RolesTagsAndInterventionsAPI(t *testing.T) {
	st := identity.NewMemoryPrincipalStore()
	SetAdminPrincipalStore(st)
	t.Cleanup(func() { SetAdminPrincipalStore(nil) })

	idp := auth.NewMockProvider([]byte("f12-test-secret-32-bytes-long!!!"), "iss", "aud")
	ledger := &principalTestLedger{}
	app := fiber.New()
	api := NewAPIGroup(app, idp, ledger)
	registerAdminConsoleDataRoutes(api, ledger)

	tok, _ := idp.Issue(auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{"ws_default"},
		Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour),
	})

	// Seed principal
	_, _ = st.Upsert(t.Context(), identity.PrincipalRecord{ID: "agt_worker_1", Kind: "agent", DisplayName: "Worker 1"})

	// Update roles & tags
	var buf bytes.Buffer
	_ = json.NewEncoder(&buf).Encode(map[string]any{
		"roles": []string{"Data-Engineer", "data-engineer", "ops"},
		"tags":  []string{"ETL", "reporting"},
	})
	req := httptest.NewRequest(http.MethodPut, "/api/v1/principals/agt_worker_1/roles-tags", &buf)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+tok)
	resp, err := app.Test(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("roles-tags status = %d", resp.StatusCode)
	}
	var updated identity.PrincipalRecord
	_ = json.NewDecoder(resp.Body).Decode(&updated)
	if len(updated.Roles) != 2 || updated.Roles[0] != "data-engineer" || len(updated.Tags) != 2 {
		t.Fatalf("unexpected roles/tags: %+v", updated)
	}
	if !ledger.hasAction("principal.roles_tags.update") {
		t.Fatalf("expected principal.roles_tags.update audit event")
	}

	// Reject invalid token
	buf.Reset()
	_ = json.NewEncoder(&buf).Encode(map[string]any{"roles": []string{"bad role!"}})
	reqBad := httptest.NewRequest(http.MethodPut, "/api/v1/principals/agt_worker_1/roles-tags", &buf)
	reqBad.Header.Set("Content-Type", "application/json")
	reqBad.Header.Set("Authorization", "Bearer "+tok)
	respBad, err := app.Test(reqBad)
	if err != nil {
		t.Fatal(err)
	}
	_ = respBad.Body.Close()
	if respBad.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid role token, got %d", respBad.StatusCode)
	}

	// Interventions endpoint reflects Prometheus counter
	metrics.Default.IncIntervention("ws_f12_test", "interactive", "steer")
	reqInt := httptest.NewRequest(http.MethodGet, "/api/v1/system/interventions?workspace_id=ws_f12_test", nil)
	reqInt.Header.Set("Authorization", "Bearer "+tok)
	respInt, err := app.Test(reqInt)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = respInt.Body.Close() }()
	if respInt.StatusCode != http.StatusOK {
		t.Fatalf("interventions status = %d", respInt.StatusCode)
	}
	var intOut struct {
		Items []InterventionRow `json:"items"`
		Total float64           `json:"total"`
	}
	_ = json.NewDecoder(respInt.Body).Decode(&intOut)
	if intOut.Total < 1 || len(intOut.Items) == 0 {
		t.Fatalf("expected >=1 intervention for ws_f12_test, got %+v", intOut)
	}
}
