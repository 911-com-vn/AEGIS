package router

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/decision"
	"github.com/gofiber/fiber/v3"
)

func TestDecisionStatsRouteAdminAuthzAndPayload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{
			Answers: map[string]decision.Answer{
				"q": {Type: decision.QuestionTypeNoul, Noul: 0.9, Confidence: 0.95},
			},
			Usage: decision.Usage{TotalInputTokens: 5000},
		})
	}))
	defer srv.Close()

	cli := decision.NewClient(decision.Config{
		Enabled:       true,
		Provider:      "gemini",
		Model:         decision.DefaultModel,
		Endpoint:      srv.URL,
		APIKey:        "test-key",
		Timeout:       2 * time.Second,
		AllowLoopback: true,
	})
	_, _ = cli.EvaluateNamed(context.Background(), "pr_rubric", false, "diff", map[string]decision.Question{"q": decision.NewNoulQuestion("ok?")})

	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{
		DecisionClient: cli,
	})

	// Non-admin caller MUST receive 403 Forbidden.
	lowTok, _ := idp.Issue(auth.Principal{ID: "usr_member", Kind: auth.KindHuman, ExpiresAt: time.Now().Add(time.Hour)})
	reqLow := httptest.NewRequest(http.MethodGet, "/api/v1/system/decision-stats", nil)
	reqLow.Header.Set("Authorization", "Bearer "+lowTok)
	respLow, err := app.Test(reqLow)
	if err != nil {
		t.Fatalf("app.Test low: %v", err)
	}
	if respLow.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 for non-admin, got %d", respLow.StatusCode)
	}

	// Admin caller receives 200 OK with live stats & per-evaluator breakdown.
	adminTok, _ := idp.Issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour)})
	reqAdm := httptest.NewRequest(http.MethodGet, "/api/v1/system/decision-stats", nil)
	reqAdm.Header.Set("Authorization", "Bearer "+adminTok)
	respAdm, err := app.Test(reqAdm)
	if err != nil {
		t.Fatalf("app.Test admin: %v", err)
	}
	if respAdm.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 for admin, got %d", respAdm.StatusCode)
	}
	var body struct {
		Enabled     bool                      `json:"enabled"`
		Model       string                    `json:"model"`
		Requests    int64                     `json:"requests"`
		InputTokens int64                     `json:"input_tokens"`
		ByEvaluator []decision.EvaluatorStats `json:"by_evaluator"`
	}
	if err := json.NewDecoder(respAdm.Body).Decode(&body); err != nil {
		t.Fatalf("decode body: %v", err)
	}
	if !body.Enabled || body.Model != decision.DefaultModel || body.Requests != 1 || body.InputTokens != 5000 || len(body.ByEvaluator) != 1 || body.ByEvaluator[0].Evaluator != "pr_rubric" {
		t.Fatalf("unexpected decision-stats payload: %+v", body)
	}
}

func TestDecisionStatsRouteCacheControlAndEvaluatorFilter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(decision.CreateDecisionResponse{Answers: map[string]decision.Answer{"q": {Type: decision.QuestionTypeNoul, Noul: 0.9}}})
	}))
	defer srv.Close()
	cli := decision.NewClient(decision.Config{Enabled: true, Provider: "gemini", Endpoint: srv.URL, APIKey: "test-key", Timeout: 2 * time.Second, AllowLoopback: true})
	for _, name := range []string{"foreman_route", "eval_judge"} {
		_, _ = cli.EvaluateNamed(context.Background(), name, false, "diff", map[string]decision.Question{"q": decision.NewNoulQuestion("ok?")})
	}
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "iss", "aud")
	RegisterSystemWiringRoutes(NewAPIGroup(app, idp, audit.NoopLedger{}), SystemWiringDeps{DecisionClient: cli})
	tok, _ := idp.Issue(auth.Principal{ID: "usr_admin", Kind: auth.KindHuman, Flags: []string{"agent.admin.console"}, ExpiresAt: time.Now().Add(time.Hour)})

	for _, tc := range []struct {
		query string
		code  int
		want  string // evaluator names, comma-joined in sorted order
	}{
		{"", http.StatusOK, "eval_judge,foreman_route"},
		{"?evaluator=foreman_route", http.StatusOK, "foreman_route"},
		{"?evaluator=unknown_eval", http.StatusOK, ""},
		{"?evaluator=../bad", http.StatusBadRequest, ""},
	} {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/system/decision-stats"+tc.query, nil)
		req.Header.Set("Authorization", "Bearer "+tok)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatalf("%s: app.Test: %v", tc.query, err)
		}
		raw, _ := io.ReadAll(resp.Body)
		if cc := resp.Header.Get("Cache-Control"); cc != "no-store" || resp.StatusCode != tc.code {
			t.Fatalf("%s: expected no-store + %d, got %q + %d", tc.query, tc.code, cc, resp.StatusCode)
		}
		var body struct {
			ByEvaluator []decision.EvaluatorStats `json:"by_evaluator"`
			Error       string                    `json:"error"`
		}
		err = json.Unmarshal(raw, &body)
		names := make([]string, 0, len(body.ByEvaluator))
		for _, ev := range body.ByEvaluator {
			names = append(names, ev.Evaluator)
		}
		if err != nil || tc.code == http.StatusBadRequest && body.Error != "invalid evaluator filter" ||
			tc.code == http.StatusOK && (strings.Join(names, ",") != tc.want || !strings.Contains(string(raw), `"by_evaluator":[`)) {
			t.Fatalf("%s: unexpected response %s (%v)", tc.query, raw, err)
		}
	}
}
