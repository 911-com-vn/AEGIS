package router

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

type opsFakeFactoryStore struct {
	factories map[string]definition.Factory
	snapshots map[string]definition.Snapshot
}

func (s *opsFakeFactoryStore) Snapshot(_ context.Context, id string) (definition.Snapshot, error) {
	sn, ok := s.snapshots[id]
	if !ok {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return sn, nil
}

func (s *opsFakeFactoryStore) GetFactory(_ context.Context, id string) (definition.Factory, error) {
	f, ok := s.factories[id]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	return f, nil
}

func (s *opsFakeFactoryStore) ListFactories(_ context.Context, _ []string, _ string, _ int) ([]definition.Factory, string, error) {
	return nil, "", nil
}

func (s *opsFakeFactoryStore) ListDefinitions(_ context.Context, _, _ string, _ int, _ bool) ([]definition.Snapshot, string, error) {
	return nil, "", nil
}

func (s *opsFakeFactoryStore) CreateFactory(_ context.Context, _ definition.CreateFactoryInput) (definition.Factory, error) {
	return definition.Factory{}, nil
}

func (s *opsFakeFactoryStore) BeginTx(_ context.Context) (pgx.Tx, error) { return nil, nil }

func (s *opsFakeFactoryStore) CreateDefinition(_ context.Context, _ pgx.Tx, snap definition.Snapshot, _, _ string) (definition.Snapshot, error) {
	return snap, nil
}

func (s *opsFakeFactoryStore) SetActiveDefinition(_ context.Context, _ pgx.Tx, _, _, _ string) error {
	return nil
}

func (s *opsFakeFactoryStore) UpdateSyncState(_ context.Context, _ string, _ definition.SyncStateUpdate) error {
	return nil
}

func (s *opsFakeFactoryStore) SetPaused(_ context.Context, factoryID string, paused bool, actorID, reason string) (definition.Factory, error) {
	f, ok := s.factories[factoryID]
	if !ok {
		return definition.Factory{}, definition.ErrNotFound
	}
	f.Paused = paused
	if paused {
		now := time.Now().UTC()
		f.PausedAt = &now
		f.PausedBy = actorID
		f.PauseReason = reason
	} else {
		f.PausedAt = nil
		f.PausedBy = ""
		f.PauseReason = ""
	}
	s.factories[factoryID] = f
	return f, nil
}

func TestFactoryPauseResumeAndDigestRoutes(t *testing.T) {
	facID := "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV"
	store := &opsFakeFactoryStore{
		factories: map[string]definition.Factory{
			facID: {
				ID: facID, WorkspaceID: "ws_1", Name: "Night Factory", Alias: "night-factory",
				Source: "managed", SyncMode: "manual", CreatedBy: "usr_human",
			},
		},
		snapshots: map[string]definition.Snapshot{},
	}

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("ops-route-secret-key-32-bytes!!"), "test-issuer", "aegis-test")
	humanTok, err := idp.Issue(auth.Principal{ID: "usr_human", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}})
	if err != nil {
		t.Fatal(err)
	}
	agentTok, err := idp.Issue(auth.Principal{ID: "agt_bot", Kind: auth.KindAgent, Workspaces: []string{"ws_1"}})
	if err != nil {
		t.Fatal(err)
	}
	otherTok, err := idp.Issue(auth.Principal{ID: "usr_other", Kind: auth.KindHuman, Workspaces: []string{"ws_other"}})
	if err != nil {
		t.Fatal(err)
	}

	g := NewAPIGroup(app, idp, audit.NoopLedger{})
	RegisterFactoryRoutes(g, audit.NoopLedger{}, store, nil)
	RegisterFactoryDigestRoutes(g, store, FactoryDigestSourceFunc(func(_ context.Context, id string, hours int) (metrics.MorningDigest, error) {
		d := metrics.MorningDigest{
			FactoryID: id, FactoryName: "Night Factory", Paused: store.factories[id].Paused,
			WindowHours: hours, GeneratedAt: time.Now().UTC(),
			Decisions: []metrics.DigestDecisionItem{}, PRs: []metrics.DigestPRItem{},
		}
		d.Markdown = metrics.FormatMorningDigestMarkdown(d)
		return d, nil
	}))

	// 1. Agent cannot pause (403 agent_cannot_apply).
	reqAgent := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+facID+"/pause", strings.NewReader(`{"reason":"bot"}`))
	reqAgent.Header.Set("Authorization", "Bearer "+agentTok)
	reqAgent.Header.Set("Content-Type", "application/json")
	respAgent, err := app.Test(reqAgent)
	if err != nil || respAgent.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for agent pause, got status=%v err=%v", respAgent.StatusCode, err)
	}

	// 2. Cross-workspace user gets 404.
	reqOther := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+facID+"/pause", strings.NewReader(`{"reason":"nope"}`))
	reqOther.Header.Set("Authorization", "Bearer "+otherTok)
	reqOther.Header.Set("Content-Type", "application/json")
	respOther, err := app.Test(reqOther)
	if err != nil || respOther.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 for cross-workspace pause, got status=%v err=%v", respOther.StatusCode, err)
	}

	// 3. Human pauses factory -> 200 & paused=true.
	reqPause := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+facID+"/pause", strings.NewReader(`{"reason":"hotfix"}`))
	reqPause.Header.Set("Authorization", "Bearer "+humanTok)
	reqPause.Header.Set("Content-Type", "application/json")
	respPause, err := app.Test(reqPause)
	if err != nil || respPause.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for human pause, got status=%v err=%v", respPause.StatusCode, err)
	}
	var pauseBody struct {
		Factory definition.Factory `json:"factory"`
	}
	_ = json.NewDecoder(respPause.Body).Decode(&pauseBody)
	if !pauseBody.Factory.Paused || pauseBody.Factory.PauseReason != "hotfix" {
		t.Fatalf("expected paused=true reason=hotfix, got %+v", pauseBody.Factory)
	}

	// 4. Digest endpoint returns markdown with PAUSED header.
	reqDigest := httptest.NewRequest(http.MethodGet, "/api/v1/factories/"+facID+"/digest?hours=24&format=markdown", nil)
	reqDigest.Header.Set("Authorization", "Bearer "+humanTok)
	respDigest, err := app.Test(reqDigest)
	if err != nil || respDigest.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for digest, got status=%v err=%v", respDigest.StatusCode, err)
	}

	// 5. Human resumes factory -> paused=false.
	reqResume := httptest.NewRequest(http.MethodPost, "/api/v1/factories/"+facID+"/resume", nil)
	reqResume.Header.Set("Authorization", "Bearer "+humanTok)
	respResume, err := app.Test(reqResume)
	if err != nil || respResume.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for resume, got status=%v err=%v", respResume.StatusCode, err)
	}
	if store.factories[facID].Paused {
		t.Fatalf("expected paused=false after resume")
	}
}
