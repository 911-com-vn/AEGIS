package integration

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestF19HighDLPExtendedPatternsKnownSecretsAndFailClosed(t *testing.T) {
	t.Setenv("AEGIS_GITHUB_TOKEN", "custom-opaque-runtime-token-987654")
	samples := []struct {
		name  string
		input string
		leak  string
	}{
		{"anthropic", "key=sk-ant-api03-abcdefghijklmnopqrstuvwxyz12345", "sk-ant-api03-"},
		{"openai_proj", "key=sk-proj-abcdefghijklmnopqrstuvwxyz12345", "sk-proj-"},
		{"github_pat", "tok=github_pat_11ABCDEFG0123456789_abcdefghijklmnop", "github_pat_"},
		{"github_ghs", "tok=ghs_1234567890abcdefghijklmnop", "ghs_"},
		{"slack_bot", "tok=xoxb-123456789012-1234567890123-abcdef", "xoxb-"},
		{"slack_app", "tok=xapp-1-A0123456789-1234567890123-abcdef", "xapp-"},
		{"linear", "tok=lin_api_1234567890abcdefghij", "lin_api_"},
		{"google", "key=AIzaSyDaGmWKa4JsXZ-HjGw7ISLn_3namBGew1x", "AIzaSy"},
		{"pem", "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEA\n-----END RSA PRIVATE KEY-----", "PRIVATE KEY"},
		{"known_env_secret", "leaked custom-opaque-runtime-token-987654 here", "custom-opaque-runtime-token-987654"},
	}

	store := NewMemoryReplyStore()
	outbound := &fakeOutboundTransport{}
	reg := NewRegistry(&OutboundHTTP{Transport: outbound}, nil)
	fanout := &ReplyFanout{Store: store, Registry: reg, Admission: NewAdmission(10, time.Second)}

	for i, tc := range samples {
		row, fresh, err := fanout.Enqueue(context.Background(), ReplyRow{
			WorkItemID: "wi_dlp_" + tc.name,
			Source:     "github",
			Kind:       ReplyResult,
			TargetRef:  json.RawMessage(`{"source":"github","kind":"issue","repo":"acme/demo","number":1}`),
			Body:       tc.input,
			EventSeq:   int64(i + 1),
		})
		if err != nil || !fresh {
			t.Fatalf("%s enqueue failed: fresh=%v err=%v", tc.name, fresh, err)
		}
		if strings.Contains(row.Body, tc.leak) {
			t.Fatalf("%s persisted unredacted body in outbox: %s", tc.name, row.Body)
		}
		if err := fanout.Dispatch(context.Background(), row); err != nil {
			t.Fatalf("%s dispatch failed: %v", tc.name, err)
		}
	}
	for _, req := range outbound.bodies {
		for _, tc := range samples {
			if strings.Contains(req, tc.leak) {
				t.Fatalf("outbound request leaked %s: %s", tc.name, req)
			}
		}
	}

	// Fail-closed when redactor errors: raw body is NEVER persisted and NEVER sent.
	failFanout := &ReplyFanout{
		Store:    store,
		Registry: reg,
		Redactor: func(string) (string, error) { return "", errors.New("redactor_crashed") },
	}
	beforeCalls := len(outbound.bodies)
	row, _, err := failFanout.Enqueue(context.Background(), ReplyRow{
		WorkItemID: "wi_dlp_fail",
		Source:     "github",
		Kind:       ReplyResult,
		TargetRef:  json.RawMessage(`{"source":"github","kind":"issue","repo":"acme/demo","number":2}`),
		Body:       "raw-secret-must-never-land-in-db",
		EventSeq:   99,
	})
	if err == nil {
		t.Fatal("expected fail-closed redaction error on enqueue")
	}
	if row.State != ReplyFailed || strings.Contains(row.Body, "raw-secret-must-never-land-in-db") {
		t.Fatalf("fail-closed enqueue stored unexpected state/body: %+v", row)
	}
	// Even if a pre-existing row has unredacted content and Dispatch redactor errors, Dispatch refuses to send.
	if err := failFanout.Dispatch(context.Background(), ReplyRow{
		ID: "rpl_fail_dispatch", WorkItemID: "wi_dlp_fail", Source: "github",
		TargetRef: json.RawMessage(`{"source":"github","kind":"issue","repo":"acme/demo","number":2}`),
		Body:      "raw-secret-must-never-be-dispatched",
	}); err == nil {
		t.Fatal("expected fail-closed redaction error on dispatch")
	}
	if len(outbound.bodies) != beforeCalls {
		t.Fatal("fail-closed dispatch must not call outbound adapter")
	}
}

type fakeOutboundTransport struct {
	bodies []string
}

func (f *fakeOutboundTransport) Do(req *http.Request) (*http.Response, error) {
	buf := make([]byte, 4096)
	n, _ := req.Body.Read(buf)
	f.bodies = append(f.bodies, string(buf[:n]))
	return &http.Response{
		StatusCode: 201,
		Body:       http.NoBody,
		Header:     http.Header{},
		Request:    req,
	}, nil
}

func TestF19HighSinkRejectsUnverifiedSourceRef(t *testing.T) {
	deliveries := NewMemoryDeliveryStore()
	replies := NewMemoryReplyStore()
	reg := NewRegistry(&OutboundHTTP{Transport: &fakeOutboundTransport{}}, nil)
	fanout := &ReplyFanout{Store: replies, Registry: reg}
	sink := &Sink{Fanout: fanout, Deliveries: deliveries}

	// Forged SourceRef with no delivery_id -> ignored, nothing enqueued.
	_ = sink.Send(context.Background(), workitem.Reply{
		WorkItemID: "wi_forged_1",
		SourceRef:  map[string]any{"provider": "github", "repo": "victim/repo", "number": 1},
		Kind:       ReplyAck,
		Body:       "forged reply",
		Refs:       map[string]any{"event_seq": int64(1), "workspace_id": "ws_a"},
	})
	if len(replies.Snapshot()) != 0 {
		t.Fatal("sink enqueued reply without verified delivery")
	}

	// Delivery belonging to ws_b must not be replied to by work item in ws_a.
	payload := []byte(`{"action":"opened","repository":{"full_name":"acme/b"},"issue":{"number":5}}`)
	dlv, _, _ := deliveries.InsertIdempotent(context.Background(), Delivery{
		ID: "dlv_ws_b", Source: "github", DeliveryID: "gh-ws-b",
		WorkspaceID: "ws_b", SignatureOK: true, PayloadSHA256: PayloadSHA256(payload), Payload: payload,
	})
	_ = sink.Send(context.Background(), workitem.Reply{
		WorkItemID: "wi_ws_a",
		SourceRef:  map[string]any{"provider": "github", "repo": "acme/b", "number": 5, "delivery_id": dlv.ID},
		Kind:       ReplyAck,
		Body:       "cross workspace",
		Refs:       map[string]any{"event_seq": int64(1), "workspace_id": "ws_a"},
	})
	if len(replies.Snapshot()) != 0 {
		t.Fatal("sink enqueued cross-workspace reply")
	}
}

func TestF19HighFireRequiresDeliveryKeyAndEnforcesLimits(t *testing.T) {
	opt := FireOptions{Mode: FireModeLive}
	if err := opt.Validate(); !errors.Is(err, ErrFireInvalidRequest) {
		t.Fatalf("missing delivery_key must fail validation, got %v", err)
	}
	lim := NewFireLimiter(2, 3, 4, nil)
	if err := lim.Allow("fac_1", "aut_1"); err != nil {
		t.Fatalf("fire 1: %v", err)
	}
	if err := lim.Allow("fac_1", "aut_1"); err != nil {
		t.Fatalf("fire 2: %v", err)
	}
	if err := lim.Allow("fac_1", "aut_1"); !errors.Is(err, ErrFireRateLimited) {
		t.Fatalf("fire 3 expected rate limit, got %v", err)
	}
	if err := lim.Allow("fac_1", "aut_2"); err != nil {
		t.Fatalf("aut_2 fire 1: %v", err)
	}
	if err := lim.Allow("fac_1", "aut_2"); err != nil {
		t.Fatalf("aut_2 fire 2: %v", err)
	}
	if err := lim.Allow("fac_1", "aut_3"); !errors.Is(err, ErrFireQuotaExceeded) {
		t.Fatalf("factory hourly quota expected, got %v", err)
	}
}

func TestF19HighSecretResolverConnectionAndEnvAllowlist(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "secrets.yaml")
	if err := os.WriteFile(file, []byte("workspaces:\n  ws_a:\n    conn:conn_a: sec_a\n    bad: env:AEGIS_PG_DSN\n  ws_b:\n    conn:conn_b: sec_b\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AEGIS_PG_DSN", "postgres://should-never-be-exposed")
	r := NewSecretResolver(file, "")
	if got := r.ResolveForConnection("ws_a", "conn_a", "github", ""); !got.Configured || string(got.Value) != "sec_a" {
		t.Fatalf("conn_a secret mismatch: %+v", got)
	}
	if got := r.ResolveForConnection("ws_b", "conn_b", "github", ""); !got.Configured || string(got.Value) != "sec_b" {
		t.Fatalf("conn_b secret mismatch: %+v", got)
	}
	if got := r.ResolveForConnection("ws_a", "conn_b", "github", ""); got.Configured {
		t.Fatalf("cross-workspace connection resolved another workspace's secret: %+v", got)
	}
	if got := r.Resolve("ws_a", "bad", ""); got.Configured {
		t.Fatal("disallowed env:AEGIS_PG_DSN must not resolve as webhook secret")
	}
}
