package router

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

type memWorkItemLookup map[string]workitem.WorkItem

func (m memWorkItemLookup) Get(_ context.Context, id string) (workitem.WorkItem, error) {
	wi, ok := m[id]
	if !ok {
		return workitem.WorkItem{}, workitem.ErrNotFound
	}
	return wi, nil
}

type memWatchdogStore struct {
	items map[string]workitem.WatchdogConfig
}

func (s *memWatchdogStore) GetWatchdog(_ context.Context, workItemID string) (workitem.WatchdogConfig, error) {
	c, ok := s.items[workItemID]
	if !ok {
		return workitem.WatchdogConfig{}, workitem.ErrWatchdogNotFound
	}
	return c, nil
}

func (s *memWatchdogStore) UpsertWatchdog(_ context.Context, cfg workitem.WatchdogConfig) (workitem.WatchdogConfig, error) {
	if cfg.ID == "" {
		cfg.ID = "wdg_test"
	}
	cfg.Enabled = true
	cfg.UpdatedAt = time.Now().UTC()
	s.items[cfg.WorkItemID] = cfg
	return cfg, nil
}

func (s *memWatchdogStore) DisableWatchdog(_ context.Context, workItemID string, now time.Time) error {
	c, ok := s.items[workItemID]
	if !ok {
		return workitem.ErrWatchdogNotFound
	}
	c.Enabled = false
	c.DisabledAt = &now
	s.items[workItemID] = c
	return nil
}

func (s *memWatchdogStore) MarkWatchdogReviewed(_ context.Context, workItemID, fp, runID string, now time.Time) error {
	c, ok := s.items[workItemID]
	if !ok {
		return workitem.ErrWatchdogNotFound
	}
	c.LastReviewedFingerprint = fp
	c.LastReviewRunID = runID
	c.LastReviewedAt = &now
	s.items[workItemID] = c
	return nil
}

func (s *memWatchdogStore) ListActiveWatchdogs(_ context.Context, _ int) ([]workitem.WatchdogConfig, error) {
	var out []workitem.WatchdogConfig
	for _, c := range s.items {
		if c.Enabled {
			out = append(out, c)
		}
	}
	return out, nil
}

func TestWorkItemWatchdogRoutes_CRUDAndR17(t *testing.T) {
	idp := auth.NewMockProvider([]byte("watchdog-test-secret-key-32-byte"), "iss", "aud")
	app := fiber.New()
	lookup := memWorkItemLookup{
		"wi_1": {ID: "wi_1", FactoryID: "fac_1", WorkspaceID: "ws_a", State: workitem.StateDone},
	}
	store := &memWatchdogStore{items: map[string]workitem.WatchdogConfig{}}
	RegisterWorkItemWatchdogRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), lookup, store, audit.NoopLedger{})

	humanTok, _ := idp.Issue(auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{"ws_a"}})
	otherTok, _ := idp.Issue(auth.Principal{ID: "usr_bob", Kind: auth.KindHuman, Workspaces: []string{"ws_b"}})
	agentTok, _ := idp.Issue(auth.Principal{ID: "agt_1", Kind: auth.KindAgent, Workspaces: []string{"ws_a"}, Flags: []string{authz.ScopeWorkItemWrite, authz.ScopeWorkItemRead}})

	do := func(method, path, tok string, body any) int {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Authorization", "Bearer "+tok)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("app.Test: %v", err)
		}
		defer resp.Body.Close()
		return resp.StatusCode
	}

	// Agent cannot configure watchdog (R17).
	if code := do(http.MethodPut, "/api/v1/work-items/wi_1/watchdog", agentTok, map[string]any{"watchdog_worker": "review"}); code != http.StatusForbidden {
		t.Fatalf("expected 403 for agent PUT watchdog, got %d", code)
	}
	// Cross-workspace human gets 404.
	if code := do(http.MethodGet, "/api/v1/work-items/wi_1/watchdog", otherTok, nil); code != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-workspace GET watchdog, got %d", code)
	}
	// Human upsert + get + soft-delete.
	if code := do(http.MethodPut, "/api/v1/work-items/wi_1/watchdog", humanTok, map[string]any{"watchdog_worker": "review", "instructions": "Verify green CI"}); code != http.StatusOK {
		t.Fatalf("expected 200 on human PUT watchdog, got %d", code)
	}
	if code := do(http.MethodGet, "/api/v1/work-items/wi_1/watchdog", humanTok, nil); code != http.StatusOK {
		t.Fatalf("expected 200 on human GET watchdog, got %d", code)
	}
	if code := do(http.MethodDelete, "/api/v1/work-items/wi_1/watchdog", humanTok, nil); code != http.StatusOK {
		t.Fatalf("expected 200 on human DELETE watchdog, got %d", code)
	}
	if store.items["wi_1"].Enabled {
		t.Fatalf("expected soft-disabled watchdog row")
	}
}
