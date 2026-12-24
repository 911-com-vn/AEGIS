// tests/integration/f20_delta_spend_purge_test.go — F20-Δ1 (F20-D11
// per-member rolling spend ceiling + hard-delete artifact purge).
package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
)

func TestF20Delta1SpendCheckerRollingPeriodOverridesAndZeroLock(t *testing.T) {
	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	b := budget.NewInMemoryTaskBudget()
	store := spendlimit.NewMemoryStore(b)
	store.Now = func() time.Time { return now }
	checker := spendlimit.NewChecker(store, b)
	checker.Now = func() time.Time { return now }
	ctx := context.Background()

	policy := spendlimit.Policy{
		WorkspaceID: f17f20deltaWS, Period: spendlimit.PeriodMonth,
		DefaultLimitUSD: 10, SharedLimitUSD: 12,
		Overrides: map[string]spendlimit.Override{
			"usr_locked":    {Mode: spendlimit.ModeCustomLimit, LimitUSD: 0},
			"usr_unlimited": {Mode: spendlimit.ModeUnlimited},
		},
	}
	if _, err := store.PutPolicy(ctx, policy, "usr_delta_admin"); err != nil {
		t.Fatal(err)
	}
	if err := checker.Charge(ctx, f17f20deltaWS, "usr_alice", 6); err != nil {
		t.Fatalf("charge 6: %v", err)
	}
	if err := checker.Check(ctx, f17f20deltaWS, "usr_alice", 5); err == nil ||
		!strings.Contains(err.Error(), spendlimit.ErrCodeExceeded) {
		t.Fatalf("expected %s, got %v", spendlimit.ErrCodeExceeded, err)
	}
	if err := checker.Check(ctx, f17f20deltaWS, "usr_alice", 3); err != nil {
		t.Fatalf("check 3 within default 10: %v", err)
	}
	// task_budget holds the rolling spend under the period bucket.
	key := spendlimit.PrincipalTaskKey(f17f20deltaWS, "usr_alice", "2026-12")
	if got := b.Spent(key); got != 6000 { // 6 USD = 6000 tenths of cents
		t.Fatalf("task_budget spent(%s) = %d, want 6000", key, got)
	}
	// Shared pool: 6 already spent; another principal may spend at most 6 more.
	if err := checker.Charge(ctx, f17f20deltaWS, "usr_bob", 5); err != nil {
		t.Fatalf("charge bob 5: %v", err)
	}
	if err := checker.Check(ctx, f17f20deltaWS, "usr_bob", 2); err == nil ||
		!strings.Contains(err.Error(), "shared pool") {
		t.Fatalf("expected shared pool cap, got %v", err)
	}
	// limit=0 is an immediate lock on new AI spend, while unlimited bypasses.
	if err := checker.Check(ctx, f17f20deltaWS, "usr_locked", 0.01); err == nil ||
		!strings.Contains(err.Error(), spendlimit.ErrCodeExceeded) {
		t.Fatalf("limit=0 must lock immediately, got %v", err)
	}
	// Unlimited bypasses the principal ceiling, but still respects shared pool.
	if err := checker.Check(ctx, f17f20deltaWS, "usr_unlimited", 1); err != nil {
		t.Fatalf("unlimited override within shared pool: %v", err)
	}
	if err := checker.Check(ctx, f17f20deltaWS, "usr_unlimited", 100); err == nil ||
		!strings.Contains(err.Error(), "shared pool") {
		t.Fatalf("shared pool must still bound unlimited principal, got %v", err)
	}
	// Rolling week bucket changes at ISO week boundary.
	if spendlimit.PeriodKey(spendlimit.PeriodWeek, now) != "2026-W52" {
		t.Fatalf("week key = %s", spendlimit.PeriodKey(spendlimit.PeriodWeek, now))
	}
	if spendlimit.PeriodKey(spendlimit.PeriodWeek, now.AddDate(0, 0, 7)) != "2026-W53" {
		t.Fatal("week key must roll to next ISO week")
	}
}

type f20deltaFixture struct {
	app       *fiber.App
	idp       *auth.MockProvider
	ledger    *f17f20deltaLedger
	checker   *spendlimit.Checker
	artifacts *artifact.Service
	blobs     *artifact.MemoryBlobStore
}

func f20deltaNewFixture(t *testing.T) *f20deltaFixture {
	t.Helper()
	b := budget.NewInMemoryTaskBudget()
	store := spendlimit.NewMemoryStore(b)
	checker := spendlimit.NewChecker(store, b)
	blobs := artifact.NewMemoryBlobStore()
	idp := f17f20deltaProvider()
	ledger := &f17f20deltaLedger{}
	svc := &artifact.Service{
		Store: artifact.NewMemoryArtifactStore(), Blobs: blobs,
		Ledger: ledger, Now: func() time.Time { return time.Now().UTC() },
	}
	app := fiber.New()
	router.RegisterF20Routes(router.NewAPIGroup(app, idp, ledger), ledger, router.F20Deps{
		Factories: f17f20deltaFactoryStore(f17f20deltaWS),
		Artifacts: svc, SpendLimits: checker,
	})
	return &f20deltaFixture{app: app, idp: idp, ledger: ledger, checker: checker, artifacts: svc, blobs: blobs}
}

func TestF20Delta1SpendLimitsRoutesAdminAuditAndZeroLock(t *testing.T) {
	f := f20deltaNewFixture(t)
	adminToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWS, true))
	memberToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWS, false))
	otherToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWSOther, true))
	path := "/api/v1/workspaces/" + f17f20deltaWS + "/spend-limits"

	// Anonymous -> 401, cross-workspace -> 404, non-admin -> 403.
	status, _ := f17f20deltaDo(t, f.app, http.MethodGet, path, "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anon GET spend-limits = %d", status)
	}
	status, _ = f17f20deltaDo(t, f.app, http.MethodGet, path, otherToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace GET = %d", status)
	}
	status, _ = f17f20deltaDo(t, f.app, http.MethodPut, path, memberToken, map[string]any{"default_limit_usd": 5})
	if status != http.StatusForbidden {
		t.Fatalf("member PUT = %d", status)
	}

	// Admin PUT with default_limit_usd=0 and per-principal overrides.
	body := map[string]any{
		"default_limit_usd": 0,
		"period":            "month",
		"shared_limit_usd":  25,
		"overrides": map[string]any{
			"usr_ceo": map[string]any{"mode": "unlimited"},
			"usr_bob": map[string]any{"mode": "custom_limit", "limit_usd": 4},
		},
	}
	status, raw := f17f20deltaDo(t, f.app, http.MethodPut, path, adminToken, body)
	if status != http.StatusOK {
		t.Fatalf("admin PUT = %d %s", status, raw)
	}
	var resp struct {
		DefaultLimitUSD float64                        `json:"default_limit_usd"`
		SharedLimitUSD  float64                        `json:"shared_limit_usd"`
		Overrides       map[string]spendlimit.Override `json:"overrides"`
	}
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DefaultLimitUSD != 0 || resp.SharedLimitUSD != 25 || resp.Overrides["usr_bob"].LimitUSD != 4 ||
		resp.Overrides["usr_ceo"].Mode != spendlimit.ModeUnlimited {
		t.Fatalf("unexpected policy: %s", raw)
	}
	if !f.ledger.has("spend_limit.updated") {
		t.Fatal("missing audit action spend_limit.updated")
	}
	// Read access (GET) works even with default_limit_usd=0; new AI spend is blocked.
	status, raw = f17f20deltaDo(t, f.app, http.MethodGet, path, adminToken, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"default_limit_usd":0`) {
		t.Fatalf("read under zero lock = %d %s", status, raw)
	}
	if err := f.checker.Check(context.Background(), f17f20deltaWS, "usr_alice", 0.01); err == nil ||
		!strings.Contains(err.Error(), spendlimit.ErrCodeExceeded) {
		t.Fatalf("zero default limit must block new AI spend, got %v", err)
	}
	if err := f.checker.Check(context.Background(), f17f20deltaWS, "usr_ceo", 10); err != nil {
		t.Fatalf("unlimited override must still allow spend: %v", err)
	}
}

func TestF20Delta1ArtifactPurgeDeletesBlobAndReturns410(t *testing.T) {
	f := f20deltaNewFixture(t)
	adminToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWS, true))
	memberToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWS, false))
	otherToken := f17f20deltaToken(t, f.idp, f17f20deltaPrincipal(f17f20deltaWSOther, true))

	a, _, err := f.artifacts.Upload(context.Background(), artifact.UploadInput{
		WorkspaceID: f17f20deltaWS, FactoryID: f17f20deltaFactory,
		WorkItemID: "wi_delta_purge", Kind: artifact.KindPlan,
		Title: "Secret plan", Content: []byte("# Secret plan content"),
		CreatedBy: "usr_delta_admin", PrincipalID: "usr_delta_admin", IsAdmin: true,
	}, "")
	if err != nil || a.StorageKey == "" {
		t.Fatalf("upload: %+v err=%v", a, err)
	}
	purgePath := "/api/v1/artifacts/" + a.ID + "/purge"
	status, _ := f17f20deltaDo(t, f.app, http.MethodPost, purgePath, "", nil)
	if status != http.StatusUnauthorized {
		t.Fatalf("anon purge = %d", status)
	}
	status, _ = f17f20deltaDo(t, f.app, http.MethodPost, purgePath, otherToken, nil)
	if status != http.StatusNotFound {
		t.Fatalf("cross-workspace purge = %d", status)
	}
	status, _ = f17f20deltaDo(t, f.app, http.MethodPost, purgePath, memberToken, nil)
	if status != http.StatusForbidden {
		t.Fatalf("non-admin purge = %d", status)
	}

	status, raw := f17f20deltaDo(t, f.app, http.MethodPost, purgePath, adminToken, nil)
	if status != http.StatusOK || !strings.Contains(string(raw), `"purged":true`) {
		t.Fatalf("admin purge = %d %s", status, raw)
	}
	if _, err := f.blobs.Get(context.Background(), a.StorageKey); err == nil {
		t.Fatal("physical blob still present after purge")
	}
	if !f.ledger.has("artifact.purged") {
		t.Fatal("missing audit action artifact.purged")
	}
	// Content and metadata after purge -> 410 Gone.
	for _, path := range []string{"/api/v1/artifacts/" + a.ID + "/content", "/api/v1/artifacts/" + a.ID} {
		status, raw = f17f20deltaDo(t, f.app, http.MethodGet, path, adminToken, nil)
		if status != http.StatusGone || !strings.Contains(string(raw), "artifact.purged") {
			t.Fatalf("GET %s after purge = %d %s", path, status, raw)
		}
	}
	items, _, err := f.artifacts.List(context.Background(), artifact.ListFilter{FactoryID: f17f20deltaFactory})
	if err != nil || len(items) != 0 {
		t.Fatalf("purged artifact still listed: %v err=%v", items, err)
	}
}
