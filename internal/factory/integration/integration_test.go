package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/workitem"
)

func f19Sign(scheme string, secret []byte, body []byte, ts string) string {
	mac := hmac.New(sha256.New, secret)
	switch scheme {
	case SchemeSlack:
		mac.Write([]byte("v0:" + ts + ":" + string(body)))
		return "v0=" + hex.EncodeToString(mac.Sum(nil))
	default:
		mac.Write(body)
		return hex.EncodeToString(mac.Sum(nil))
	}
}

func TestVerifierSchemesAndFailClosed(t *testing.T) {
	secret := []byte("f19-secret")
	body := []byte(`{"action":"opened","webhookTimestamp":` + strconv.FormatInt(time.Now().UnixMilli(), 10) + `}`)
	now := time.Now

	h := http.Header{}
	h.Set("X-Hub-Signature-256", "sha256="+f19Sign(SchemeGitHub, secret, body, ""))
	v, err := NewVerifier(SchemeGitHub, secret)
	if err != nil {
		t.Fatal(err)
	}
	if err := v.Verify(h, body, nil); err != nil {
		t.Fatalf("github valid: %v", err)
	}
	if err := v.Verify(h, append(body, ' '), nil); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("github tampered raw body: %v", err)
	}
	if err := v.Verify(http.Header{}, body, nil); !errors.Is(err, ErrMissingSignature) {
		t.Fatalf("github missing: %v", err)
	}

	// Linear timestamp skew (60s).
	lh := http.Header{}
	ts := strconv.FormatInt(time.Now().UnixMilli(), 10)
	lbody := []byte(`{"type":"Issue","action":"create","webhookTimestamp":` + ts + `}`)
	lh.Set("Linear-Signature", f19Sign(SchemeLinear, secret, lbody, ""))
	lv, _ := NewVerifier(SchemeLinear, secret)
	lv.Now = now
	if err := lv.Verify(lh, lbody, nil); err != nil {
		t.Fatalf("linear valid: %v", err)
	}
	oldBody := []byte(`{"type":"Issue","action":"create","webhookTimestamp":` + strconv.FormatInt(time.Now().Add(-5*time.Minute).UnixMilli(), 10) + `}`)
	oh := http.Header{}
	oh.Set("Linear-Signature", f19Sign(SchemeLinear, secret, oldBody, ""))
	if err := lv.Verify(oh, oldBody, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("linear skew: %v", err)
	}

	// Slack v0 with timestamp skew (300s).
	sts := strconv.FormatInt(time.Now().Unix(), 10)
	sh := http.Header{}
	sh.Set("X-Slack-Request-Timestamp", sts)
	sh.Set("X-Slack-Signature", f19Sign(SchemeSlack, secret, body, sts))
	sv, _ := NewVerifier(SchemeSlack, secret)
	sv.Now = now
	if err := sv.Verify(sh, body, nil); err != nil {
		t.Fatalf("slack valid: %v", err)
	}
	sh.Set("X-Slack-Request-Timestamp", strconv.FormatInt(time.Now().Add(-10*time.Minute).Unix(), 10))
	if err := sv.Verify(sh, body, nil); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("slack skew: %v", err)
	}

	// aegis-v1 / token / url-token
	ah := http.Header{}
	ah.Set("X-AEGIS-Signature", "v1="+hex.EncodeToString(hmacSum(secret, body)))
	av, _ := NewVerifier(SchemeAegisV1, secret)
	if err := av.Verify(ah, body, nil); err != nil {
		t.Fatalf("aegis-v1 valid: %v", err)
	}
	tv, _ := NewVerifier(SchemeToken, secret)
	th := http.Header{}
	th.Set("Authorization", "Bearer "+string(secret))
	if err := tv.Verify(th, body, nil); err != nil {
		t.Fatalf("token valid: %v", err)
	}
	th.Set("Authorization", "Bearer wrong")
	if err := tv.Verify(th, body, nil); !errors.Is(err, ErrBadSignature) {
		t.Fatalf("token bad: %v", err)
	}
	uv, _ := NewVerifier(SchemeURLToken, secret)
	if err := uv.Verify(http.Header{}, body, url.Values{"token": {string(secret)}}); err != nil {
		t.Fatalf("url-token valid: %v", err)
	}

	// Fail closed: no dev default.
	if _, err := NewVerifier(SchemeGitHub, nil); !errors.Is(err, ErrSecretUnconfigured) {
		t.Fatalf("empty secret must fail closed: %v", err)
	}
}

func hmacSum(secret, body []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	return mac.Sum(nil)
}

func TestSecretResolverFileEnvAndFailClosed(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "secrets.yaml")
	if err := os.WriteFile(file, []byte("workspaces:\n  ws_f19:\n    github: env:F19_TEST_SECRET\n    sentry: file-secret\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("F19_TEST_SECRET", "from-file-env")
	t.Setenv("AEGIS_GITHUB_WEBHOOK_SECRET", "builtin")
	r := NewSecretResolver(file, "")
	got := r.Resolve("ws_f19", "github", "")
	if !got.Configured || string(got.Value) != "from-file-env" {
		t.Fatalf("file env wins: %+v", got)
	}
	builtin := r.Resolve("ws_other", "github", "")
	if !builtin.Configured || string(builtin.Value) != "builtin" {
		t.Fatalf("builtin env: %+v", builtin)
	}
	custom := NewSecretResolver("", "SENTRY_HOOK")
	t.Setenv("AEGIS_SECRET_SENTRY_HOOK", "custom-secret")
	if c := custom.Resolve("ws_f19", "sentry", ""); !c.Configured || string(c.Value) != "custom-secret" {
		t.Fatalf("custom env: %+v", c)
	}
	if missing := NewSecretResolver("", "").Resolve("ws_f19", "nonexistent", ""); missing.Configured {
		t.Fatal("missing secret must be unconfigured (503 fail-closed)")
	}
}

func TestFilterMatrix(t *testing.T) {
	gh := func(eventName, body string) Event {
		return Event{Source: "github", Provider: "github", EventKind: "github." + eventName,
			Data: json.RawMessage(body)}
	}
	labeled := gh("issue_labeled", `{"repository":{"full_name":"acme-eng/storefront"},
		"label":{"name":"factory-ready"},"issue":{"labels":[{"name":"factory-ready"},{"name":"bug"}]},
		"sender":{"login":"alice","type":"User"}}`)
	ok, err := Match("github", "issue_labeled", Filter{
		"repos": []any{"acme-eng/storefront"},
		"labels": map[string]any{"in": []any{"factory-ready"}},
	}, labeled)
	if err != nil || !ok {
		t.Fatalf("AND + any-value: ok=%v err=%v", ok, err)
	}
	// not_in on issue_labeled checks current labels.
	ok, err = Match("github", "issue_labeled", Filter{
		"repos":  []any{"acme-eng/storefront"},
		"labels": map[string]any{"not_in": []any{"bug"}},
	}, labeled)
	if err != nil || ok {
		t.Fatalf("not_in current labels: ok=%v err=%v", ok, err)
	}
	// Bot sender skipped by default (skip_bots omitted).
	bot := gh("issue_labeled", `{"repository":{"full_name":"acme-eng/storefront"},
		"label":{"name":"factory-ready"},"sender":{"login":"dependabot[bot]","type":"Bot"}}`)
	ok, err = Match("github", "issue_labeled", Filter{"repos": []any{"acme-eng/storefront"}}, bot)
	if err != nil || ok {
		t.Fatalf("default skip_bots=all: ok=%v err=%v", ok, err)
	}
	ok, err = Match("github", "issue_labeled", Filter{
		"repos": []any{"acme-eng/storefront"}, "skip_bots": "none",
	}, bot)
	if err != nil || !ok {
		t.Fatalf("skip_bots=none: ok=%v err=%v", ok, err)
	}
	// Empty wildcard, unknown key reject, conflicting matcher.
	ok, err = Match("github", "issue_labeled", Filter{"repos": []any{}, "labels": map[string]any{}}, labeled)
	if err != nil || !ok {
		t.Fatalf("empty wildcard: ok=%v err=%v", ok, err)
	}
	if err := ValidateFilter("github", "issue_labeled", Filter{"repos": []any{"a/b"}, "bogus": []any{"x"}}); !errors.Is(err, ErrUnknownFilterKey) {
		t.Fatalf("unknown key: %v", err)
	}
	if err := ValidateFilter("github", "issue_labeled", Filter{"repos": []any{"a/b"}, "labels": map[string]any{"in": []any{"ready"}, "not_in": []any{"ready"}}}); !errors.Is(err, ErrConflictingMatcher) {
		t.Fatalf("conflicting matcher: %v", err)
	}
	// Custom webhook nested payload matcher.
	wev := Event{Source: "sentry", Provider: "webhook", EventKind: "webhook.received",
		WebhookName: "sentry", Data: json.RawMessage(`{"action":"opened","pull_request":{"draft":false}}`)}
	ok, err = Match("webhook", "received", Filter{
		"webhook_ids": []any{"sentry"},
		"payload": map[string]any{
			"action":       []any{"opened"},
			"pull_request": map[string]any{"draft": []any{false}},
		},
	}, wev)
	if err != nil || !ok {
		t.Fatalf("nested payload: ok=%v err=%v", ok, err)
	}
}

func TestAdapterRegistryAndNormalization(t *testing.T) {
	reg := NewRegistry(nil, nil)
	if a, err := reg.Get("gitlab"); err != nil || a.Source() != "gitlab" {
		t.Fatalf("gitlab must resolve to GitLabAdapter, got a=%v err=%v", a, err)
	}
	if _, err := reg.Get("unknown_provider"); !errors.Is(err, ErrUnknownSource) {
		t.Fatalf("unknown must be unknown_source, got %v", err)
	}
	gh, err := reg.Get("github")
	if err != nil {
		t.Fatal(err)
	}
	merged := []byte(`{"action":"closed","repository":{"full_name":"acme/app"},"pull_request":{"number":7,"merged":true,"head":{"ref":"aegis/wi_ABC12345"},"body":"AEGIS-Work-Item: wi_ABC12345"}}`)
	ev, err := gh.Normalize(merged)
	if err != nil || ev.EventKind != "github.pull_request_merged" || !ev.Merged {
		t.Fatalf("merged event: %+v err=%v", ev, err)
	}
	unmerged := []byte(`{"action":"closed","repository":{"full_name":"acme/app"},"pull_request":{"number":7,"merged":false}}`)
	ev, err = gh.Normalize(unmerged)
	if err != nil || ev.EventKind != "github.pull_request_closed" || ev.Merged {
		t.Fatalf("unmerged event: %+v err=%v", ev, err)
	}
	if in := ParseMergeInput(Event{Data: merged, Merged: true}); in.PRNumber != 7 || in.Repo != "acme/app" || !in.Merged {
		t.Fatalf("merge input: %+v", in)
	}
}

func TestDeliveryIdempotencyAndReplyRedaction(t *testing.T) {
	store := NewMemoryDeliveryStore()
	d := Delivery{Source: "github", DeliveryID: "dlv-1", SignatureOK: true, PayloadSHA256: PayloadSHA256([]byte("{}"))}
	_, fresh, err := store.InsertIdempotent(context.Background(), d)
	if err != nil || !fresh {
		t.Fatalf("first insert: fresh=%v err=%v", fresh, err)
	}
	_, fresh, err = store.InsertIdempotent(context.Background(), Delivery{Source: "github", DeliveryID: "dlv-1", SignatureOK: true})
	if err != nil || fresh {
		t.Fatalf("duplicate insert must be idempotent: fresh=%v err=%v", fresh, err)
	}
	if len(store.Snapshot()) != 1 {
		t.Fatal("duplicate created an extra delivery row")
	}

	// Reply redaction + attribution headers.
	tr := &f19Transport{status: 201, body: `{"html_url":"https://github.com/acme/app/issues/1#issuecomment-1"}`}
	out := &OutboundHTTP{Transport: tr}
	reg := NewRegistry(out, nil)
	t.Setenv("AEGIS_GITHUB_TOKEN", "ghp_superSecretToken123456")
	fanout := &ReplyFanout{Store: NewMemoryReplyStore(), Registry: reg}
	row, fresh, err := fanout.Enqueue(context.Background(), ReplyRow{
		WorkItemID: "wi_ABC12345", Source: "github", Kind: ReplyAck,
		TargetRef: json.RawMessage(`{"source":"github","kind":"issue","repo":"acme/app","number":1}`),
		Body:      "Contact alice@example.com or use ghp_abcdefghijklmnopqrst",
		AuthorityChain: `["usr_alice"]`,
	})
	if err != nil || !fresh {
		t.Fatalf("reply enqueue: fresh=%v err=%v", fresh, err)
	}
	if err := fanout.Dispatch(context.Background(), row); err != nil {
		t.Fatal(err)
	}
	if len(tr.requests) != 1 {
		t.Fatalf("expected 1 outbound request, got %d", len(tr.requests))
	}
	req := tr.requests[0]
	if strings.Contains(req.body, "alice@example.com") || strings.Contains(req.body, "ghp_abcdefghijklmnopqrst") {
		t.Fatalf("outbound body leaked PII/secret: %s", req.body)
	}
	if req.header.Get(HeaderWorkItem) != "wi_ABC12345" {
		t.Fatalf("missing attribution header: %v", req.header)
	}
	if req.header.Get(HeaderAuthorityChainHash) != AuthorityChainHash(`["usr_alice"]`) {
		t.Fatalf("bad authority chain hash: %v", req.header)
	}
}

type f19Transport struct {
	status   int
	body     string
	requests []f19CapturedReq
}

type f19CapturedReq struct {
	body   string
	header http.Header
}

func (t *f19Transport) Do(req *http.Request) (*http.Response, error) {
	var b strings.Builder
	if req.Body != nil {
		buf := make([]byte, 1<<16)
		n, _ := req.Body.Read(buf)
		b.Write(buf[:n])
	}
	t.requests = append(t.requests, f19CapturedReq{body: b.String(), header: req.Header.Clone()})
	return &http.Response{
		StatusCode: t.status,
		Body:       http.NoBody,
		Header:     http.Header{},
		Request:    req,
	}, nil
}

func TestAdmissionSessionStatements(t *testing.T) {
	a := NewAdmission(2, 1500*time.Millisecond)
	stmts := a.SessionStatements("github", "dlv_01", `["usr_alice"]`)
	if len(stmts) != 3 {
		t.Fatalf("stmts=%v", stmts)
	}
	if stmts[0] != "SET LOCAL application_name = 'aegis:f19:github:dlv_01'" {
		t.Fatalf("app name stmt=%q", stmts[0])
	}
	if !strings.Contains(stmts[1], "SET LOCAL aegis.authority_chain") || stmts[2] != "SET LOCAL statement_timeout = 1500" {
		t.Fatalf("stmts=%v", stmts)
	}
	rel, err := a.Acquire(context.Background(), "ws_f19")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(context.Background(), "ws_f19"); err != nil {
		t.Fatal(err)
	}
	if _, err := a.Acquire(context.Background(), "ws_f19"); !errors.Is(err, ErrAdmissionThrottled) {
		t.Fatalf("expected throttle, got %v", err)
	}
	rel()
}

func TestMergeHandlerPriorityAndUnmergedNoop(t *testing.T) {
	notifier := &f19MergeNotifier{}
	h := &MergeHandler{Artifacts: &f19Artifacts{id: "wi_FROM_ARTIFACT"}, Notifier: notifier}
	in := MergeInput{Repo: "acme/app", PRNumber: 7, Merged: true, HeadRef: "aegis/wi_wi_FROM_BRANCH"}
	outcome, err := h.Handle(context.Background(), in)
	if err != nil || outcome != "done" || notifier.calls != 1 || notifier.last.WorkItemID != "wi_FROM_ARTIFACT" {
		t.Fatalf("priority 1: outcome=%s err=%v calls=%d last=%+v", outcome, err, notifier.calls, notifier.last)
	}
	// Unmerged close is strict no-op.
	in.Merged = false
	outcome, err = h.Handle(context.Background(), in)
	if err != nil || outcome != "ignored" || notifier.calls != 1 {
		t.Fatalf("unmerged must be no-op: outcome=%s err=%v calls=%d", outcome, err, notifier.calls)
	}
}

type f19MergeNotifier struct {
	calls int
	last  workitem.MergeNotification
}

func (n *f19MergeNotifier) OnMergeNotification(_ context.Context, m workitem.MergeNotification) error {
	n.calls++
	n.last = m
	return nil
}

type f19Artifacts struct {
	id string
}

func (a *f19Artifacts) FindPRLink(context.Context, string, int) (string, bool, error) {
	return a.id, a.id != "", nil
}

var _ = httptest.NewRequest
