package approval

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
	"github.com/gofiber/fiber/v3"
)

const testDeciderSecret = "decider-secret-decider-secret-32"

func testDeciders(t *testing.T) map[string]ExternalDecider {
	t.Helper()
	cfg := &RoutingConfig{Routes: []Route{{WorkspaceID: "ws_a", ExternalDeciders: []ExternalDecider{
		{ID: "pager", SecretEnv: "K", Actions: []string{"factory.gate"}},
	}}}}
	d, errs := cfg.Deciders(func(string) string { return testDeciderSecret })
	if len(errs) != 0 {
		t.Fatal(errs)
	}
	return d
}

func TestDecidersAreClosedByDefault(t *testing.T) {
	ok := ExternalDecider{ID: "ok", SecretEnv: "GOOD", Actions: []string{"factory.gate"}}
	with := func(id string, change func(*ExternalDecider)) ExternalDecider {
		d := ok
		d.ID = id
		change(&d)
		return d
	}
	cfg := &RoutingConfig{Routes: []Route{
		{WorkspaceID: "ws_a", ExternalDeciders: []ExternalDecider{
			ok,
			with("unset", func(d *ExternalDecider) { d.SecretEnv = "MISSING" }),
			with("short", func(d *ExternalDecider) { d.SecretEnv = "SHORT" }),
			with("noenv", func(d *ExternalDecider) { d.SecretEnv = "" }),
			with("noactions", func(d *ExternalDecider) { d.Actions = nil }),
			with("wildcard", func(d *ExternalDecider) { d.Actions = []string{"factory.*"} }),
			with("destroyer", func(d *ExternalDecider) { d.MaxRisk = capability.RiskDestructive }),
			with("odd", func(d *ExternalDecider) { d.Decisions = []string{"yes"} }),
			with("twice", func(*ExternalDecider) {}),
		}},
		{WorkspaceID: "ws_b", ExternalDeciders: []ExternalDecider{with("twice", func(*ExternalDecider) {})}},
	}}
	got, errs := cfg.Deciders(func(k string) string {
		return map[string]string{"GOOD": testDeciderSecret, "SHORT": "abc"}[k]
	})
	if len(got) != 1 || got["ok"].WorkspaceID != "ws_a" {
		t.Fatalf("usable = %v", got)
	}
	if len(errs) != 9 {
		t.Fatalf("errors = %d: %v", len(errs), errs)
	}
	if none, errs := (*RoutingConfig)(nil).Deciders(nil); len(none) != 0 || errs != nil {
		t.Fatal("no routing config must mean no deciders")
	}
}

func TestDeciderAllowsOnlyWhatIsListed(t *testing.T) {
	d := testDeciders(t)["pager"]
	gate := capability.Approval{Action: "factory.gate", RiskClass: capability.RiskWriteShared}
	if !d.Allows(gate, ExternalDeny) || d.Allows(gate, ExternalApprove) {
		t.Fatal("the default is deny only")
	}
	d.Decisions = []string{ExternalApprove, ExternalDeny}
	d.Actions = []string{"factory.gate", "factory.improvement", "acp.permission:shell"}
	for _, a := range []capability.Approval{
		{Action: "factory.improvement", RiskClass: capability.RiskWriteShared},
		{Action: "acp.permission:shell", RiskClass: capability.RiskWriteLocal},
		{Action: "factory.gate", RiskClass: capability.RiskDestructive},
		{Action: "factory.gate", RiskClass: "unknown"},
		{Action: "other", RiskClass: capability.RiskWriteLocal},
	} {
		if d.Allows(a, ExternalApprove) {
			t.Errorf("allowed %s %s", a.Action, a.RiskClass)
		}
	}
	d.MaxRisk = capability.RiskWriteLocal
	if d.Allows(gate, ExternalApprove) {
		t.Error("max_risk ignored")
	}
}

func TestDecisionWebhookAuthentication(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	applied := 0
	app := fiber.New()
	RegisterDecisionWebhook(app, testDeciders(t), func() time.Time { return now }, func(c fiber.Ctx, _ ExternalDecider, _ ExternalDecision) error {
		applied++
		return c.SendStatus(http.StatusOK)
	})
	body := []byte(`{"approval_id":"apr_1","decision":"deny"}`)
	ts := strconv.FormatInt(now.Unix(), 10)
	good := SignDecision([]byte(testDeciderSecret), "pager", ts, body)
	old := strconv.FormatInt(now.Add(-6*time.Minute).Unix(), 10)
	// What the gateway puts on its own notifications, with the same key.
	outbound := NewWebhookVerifier([]byte(testDeciderSecret)).Sign(body)

	for _, c := range []struct {
		name, path, ts, sig string
		body                []byte
		want                int
	}{
		{"valid", "/pager", ts, good, body, http.StatusOK},
		{"bare path", "", ts, good, body, http.StatusUnauthorized},
		{"unknown decider", "/other", ts, good, body, http.StatusUnauthorized},
		{"no signature", "/pager", ts, "", body, http.StatusUnauthorized},
		{"outbound signature", "/pager", ts, outbound, body, http.StatusUnauthorized},
		{"changed body", "/pager", ts, good, []byte(`{"approval_id":"apr_2","decision":"deny"}`), http.StatusUnauthorized},
		{"changed time", "/pager", strconv.FormatInt(now.Unix()+1, 10), good, body, http.StatusUnauthorized},
		{"stale", "/pager", old, SignDecision([]byte(testDeciderSecret), "pager", old, body), body, http.StatusUnauthorized},
		{"bad decision", "/pager", ts, SignDecision([]byte(testDeciderSecret), "pager", ts, []byte(`{"approval_id":"a","decision":"yes"}`)), []byte(`{"approval_id":"a","decision":"yes"}`), http.StatusBadRequest},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/webhooks/approvals"+c.path, bytes.NewReader(c.body))
		req.Header.Set("X-AEGIS-Timestamp", c.ts)
		req.Header.Set("X-AEGIS-Signature", c.sig)
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != c.want {
			t.Errorf("%s: got %d want %d", c.name, resp.StatusCode, c.want)
		}
	}
	if applied != 1 {
		t.Fatalf("applied %d times, want 1", applied)
	}
}
