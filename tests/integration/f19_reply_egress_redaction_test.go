// tests/integration/f19_reply_egress_redaction_test.go — enforces R32 (D19.9).
//
// Every F19 outbound reply passes internal/redact (blocks PII/secrets) and
// carries X-AEGIS-Work-Item + X-AEGIS-Authority-Chain-Hash. Outbox dedupe_key
// makes fan-out at-least-once, and reply failures never block work item state.
package integration

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func f19OutboundReply(t *testing.T, h *f19Harness, body, chain string) integration.ReplyRow {
	t.Helper()
	fanout := &integration.ReplyFanout{Store: h.replies, Registry: h.registry, Admission: h.admission}
	row, _, err := fanout.Enqueue(context.Background(), integration.ReplyRow{
		WorkItemID: "wi_F19REPLY001", Source: "github", Kind: integration.ReplyAck,
		TargetRef: json.RawMessage(`{"source":"github","kind":"issue","repo":"acme/demo","number":11}`),
		Body: body, EventSeq: 1, AuthorityChain: chain,
	})
	if err != nil {
		t.Fatal(err)
	}
	if row.DedupeKey != "wi:wi_F19REPLY001:1:ack" {
		t.Fatalf("dedupe key=%s", row.DedupeKey)
	}
	if err := fanout.Dispatch(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	return row
}

func TestF19OutboundReplyRedactedAndAttributed(t *testing.T) {
	h := f19NewHarness(t)
	body := "Done. Contact alice@example.com or token ghp_abcdefghijklmnopqrstuv; IP 10.1.2.3"
	f19OutboundReply(t, h, body, `["usr_alice"]`)

	if len(h.outbound.requests) != 1 {
		t.Fatalf("outbound calls=%d", len(h.outbound.requests))
	}
	req := h.outbound.requests[0]
	for _, leak := range []string{"alice@example.com", "ghp_abcdefghijklmnopqrstuv", "10.1.2.3"} {
		if strings.Contains(req.Body, leak) || strings.Contains(string(req.URL), leak) {
			t.Fatalf("outbound leaked %q: %s", leak, req.Body)
		}
	}
	if got := req.Header.Get(integration.HeaderWorkItem); got != "wi_F19REPLY001" {
		t.Fatalf("missing %s: %v", integration.HeaderWorkItem, req.Header)
	}
	wantHash := integration.AuthorityChainHash(`["usr_alice"]`)
	if got := req.Header.Get(integration.HeaderAuthorityChainHash); got != wantHash {
		t.Fatalf("bad %s: got %s want %s", integration.HeaderAuthorityChainHash, got, wantHash)
	}
	if !strings.Contains(req.Body, "***") {
		t.Fatalf("expected redaction marker in body: %s", req.Body)
	}

	// Dedupe: re-enqueuing the same key makes no second outbound call.
	fanout := &integration.ReplyFanout{Store: h.replies, Registry: h.registry, Admission: h.admission}
	_, fresh, err := fanout.Enqueue(context.Background(), integration.ReplyRow{
		WorkItemID: "wi_F19REPLY001", Kind: integration.ReplyAck, EventSeq: 1, Body: "duplicate",
	})
	if err != nil || fresh || len(h.outbound.requests) != 1 {
		t.Fatalf("dedupe failed: fresh=%v err=%v calls=%d", fresh, err, len(h.outbound.requests))
	}
}

func TestF19ReplyFailureNeverBlocksWorkItem(t *testing.T) {
	h := f19NewHarness(t)
	h.outbound.status = 422 // permanent 4xx -> failed, no retry
	payload := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"},"issue":{"number":12,"title":"Reply fixture"}}`)
	dlv, _, derr := h.deliveries.InsertIdempotent(context.Background(), integration.Delivery{
		ID: "dlv_reply_002", Source: "github", DeliveryID: "gh-reply-002",
		WorkspaceID: "ws_f19", SignatureOK: true,
		PayloadSHA256: integration.PayloadSHA256(payload), Payload: payload,
		ProcessStatus: integration.StatusDone,
	})
	if derr != nil {
		t.Fatal(derr)
	}
	fanout := &integration.ReplyFanout{Store: h.replies, Registry: h.registry, Admission: h.admission}
	sink := &integration.Sink{Fanout: fanout, Deliveries: h.deliveries}
	if err := sink.Send(context.Background(), workitem.Reply{
		WorkItemID: "wi_F19REPLY002",
		SourceRef: map[string]any{
			"provider": "github", "repo": "acme/demo", "number": 12, "kind": "issue",
			"delivery_id": dlv.ID,
		},
		Kind: integration.ReplyResult, Body: "Secret ghp_abcdefghijklmnopqrstuv leaked?",
		Refs: map[string]any{"event_seq": int64(3), "authority_chain": `["usr_alice"]`, "workspace_id": "ws_f19"},
	}); err != nil {
		t.Fatalf("ReplySink must be best-effort, got %v", err)
	}
	queued, err := h.replies.Get(context.Background(), "wi:wi_F19REPLY002:3:result")
	if err != nil {
		t.Fatal(err)
	}
	if err := fanout.Dispatch(context.Background(), queued); err != nil {
		t.Fatal(err)
	}
	row, err := h.replies.Get(context.Background(), "wi:wi_F19REPLY002:3:result")
	if err != nil || row.State != integration.ReplyFailed {
		t.Fatalf("outbox state=%s err=%v", row.State, err)
	}
	if strings.Contains(row.Body, "ghp_abcdefghijklmnopqrstuv") {
		t.Fatalf("persisted body unredacted: %s", row.Body)
	}
	// 5xx / 429 stays pending for retry.
	h.outbound.status = 503
	_, _, _ = fanout.Enqueue(context.Background(), integration.ReplyRow{
		WorkItemID: "wi_F19REPLY003", Source: "github", Kind: integration.ReplyResult,
		TargetRef: json.RawMessage(`{"source":"github","repo":"acme/demo","number":13}`),
		Body: "retry me", EventSeq: 4,
	})
	retry, _ := fanout.Store.Get(context.Background(), "wi:wi_F19REPLY003:4:result")
	if err := fanout.Dispatch(context.Background(), retry); err != nil {
		t.Fatal(err)
	}
	after, _ := fanout.Store.Get(context.Background(), "wi:wi_F19REPLY003:4:result")
	if after.State != integration.ReplyPending || after.Attempts != 1 {
		t.Fatalf("5xx should remain pending for retry: %+v", after)
	}
}

func TestF19IntegrationsEndpointsHideSecretsAndPayloads(t *testing.T) {
	h := f19NewHarness(t)
	token := fxToken(t, h.idp, auth.Principal{
		ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace},
	})
	status, raw := f19Do(t, h.app, http.MethodGet, "/api/v1/factories/"+wifFactoryID+"/integrations", nil,
		map[string]string{"Authorization": "Bearer " + token})
	if status != 200 {
		t.Fatalf("GET integrations: status=%d body=%s", status, raw)
	}
	for _, secret := range []string{f19SecretGitHub, f19SecretLinear, f19SecretSlack} {
		if strings.Contains(string(raw), secret) {
			t.Fatalf("GET integrations leaked secret: %s", raw)
		}
	}
	if !strings.Contains(string(raw), `"secret_configured":true`) || !strings.Contains(string(raw), `"planned"`) {
		t.Fatalf("unexpected integrations response: %s", raw)
	}

	// Non-admin cannot see delivery payload.
	body := []byte(`{"action":"opened","repository":{"full_name":"acme/demo"},"issue":{"number":9,"title":"Payload privacy"}}`)
	status, _ = f19Do(t, h.app, http.MethodPost, "/api/v1/webhooks/github", body, f19GithubHeaders(body, "dlv-privacy-1"))
	if status != 202 {
		t.Fatalf("ingress: %d", status)
	}
	// An accepted-but-unmatched delivery has NULL factory_id until resolution;
	// link it to the fixture factory to exercise the factory-scoped ledger.
	privacyRow, err := h.deliveries.GetByExternalID(context.Background(), "github", "dlv-privacy-1")
	if err != nil {
		t.Fatal(err)
	}
	facID := wifFactoryID
	_, _ = h.deliveries.Update(context.Background(), privacyRow.ID, integration.DeliveryPatch{FactoryID: &facID})
	status, raw = f19Do(t, h.app, http.MethodGet, "/api/v1/factories/"+wifFactoryID+"/integrations/deliveries?include_payload=true", nil,
		map[string]string{"Authorization": "Bearer " + token})
	if status != 200 || strings.Contains(string(raw), "Payload privacy") {
		t.Fatalf("non-admin payload leaked: status=%d body=%s", status, raw)
	}

	// Admin + include_payload=true gets redacted payload.
	admin := auth.Principal{
		ID: "usr_admin", Kind: auth.KindHuman, Workspaces: []string{wifWorkspace},
		Flags: []string{authz.AdminFlag},
	}
	adminToken := fxToken(t, h.idp, admin)
	status, raw = f19Do(t, h.app, http.MethodGet, "/api/v1/factories/"+wifFactoryID+"/integrations/deliveries?include_payload=true", nil,
		map[string]string{"Authorization": "Bearer " + adminToken})
	if status != 200 || !strings.Contains(string(raw), `"payload"`) {
		t.Fatalf("admin payload: status=%d body=%s", status, raw)
	}

	// Different workspace -> 404 factory_not_found.
	other := fxToken(t, h.idp, fxHuman("ws-other"))
	status, _ = f19Do(t, h.app, http.MethodGet, "/api/v1/factories/"+wifFactoryID+"/automations", nil,
		map[string]string{"Authorization": "Bearer " + other})
	if status != 404 {
		t.Fatalf("other workspace must get 404, got %d", status)
	}
}
