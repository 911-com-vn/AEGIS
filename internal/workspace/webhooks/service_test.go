package webhooks

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/integration"
)

type envSecret struct{ val string }

func (e envSecret) Lookup(_ context.Context, _ string) ([]byte, error) {
	if e.val == "" {
		return nil, errors.New("secret_unconfigured")
	}
	return []byte(e.val), nil
}

type capturedReq struct {
	body      string
	signature string
	delivery  string
	event     string
}

type failingDoer struct {
	reqs     []capturedReq
	failN    int
	lastCode int
}

func (d *failingDoer) Do(req *http.Request) (*http.Response, error) {
	b, _ := io.ReadAll(req.Body)
	d.reqs = append(d.reqs, capturedReq{
		body: string(b), signature: req.Header.Get(SignatureHeader),
		delivery: req.Header.Get(DeliveryHeader), event: req.Header.Get(EventHeader),
	})
	status := d.lastCode
	if status == 0 {
		status = 200
	}
	if len(d.reqs) <= d.failN {
		return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader("")), Header: http.Header{}, Request: req}, nil
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("ok")), Header: http.Header{}, Request: req}, nil
}

func principal(ws string) auth.Principal {
	return auth.Principal{ID: "usr_alice", Kind: auth.KindHuman, Workspaces: []string{ws}}
}

func TestSSRFGuardBlocksNonHTTPSPrivateLoopbackLinkLocal(t *testing.T) {
	ctx := context.Background()
	g := &Guard{Resolve: func(_ context.Context, host string) ([]net.IP, error) {
		switch host {
		case "resolves-private.example":
			return []net.IP{net.ParseIP("10.1.2.3")}, nil
		case "resolves-metadata.example":
			return []net.IP{net.ParseIP("169.254.169.254")}, nil
		default:
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		}
	}}
	blocked := []string{
		"http://hooks.example.com/x",
		"https://127.0.0.1/hook",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.0/8",
		"https://10.1.2.3/hook",
		"https://192.168.1.10/hook",
		"https://[::1]/hook",
		"https://localhost/hook",
		"https://resolves-private.example/hook",
		"https://resolves-metadata.example/hook",
	}
	for _, raw := range blocked {
		if err := g.ValidateTarget(ctx, raw); err == nil || !errors.Is(err, ErrSSRFBlocked) {
			t.Errorf("target %q must be ssrf_blocked, got %v", raw, err)
		}
	}
	if err := g.ValidateTarget(ctx, "https://hooks.example.com/aegis"); err != nil {
		t.Fatalf("public HTTPS must pass: %v", err)
	}
}

func TestRegisterSignRedactAndExponentialRetry(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore()
	doer := &failingDoer{failN: 2}
	var slept []time.Duration
	svc := &Service{
		Store: store, Secrets: envSecret{val: "whsec_f21SigningSecret123"},
		Guard: &Guard{Resolve: func(_ context.Context, _ string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		}},
		Doer: doer, BaseBackoff: 100 * time.Millisecond,
		Sleep: func(_ context.Context, d time.Duration) error { slept = append(slept, d); return nil },
	}
	if _, err := svc.Register(ctx, principal("ws_a"), RegisterInput{
		WorkspaceID: "ws_a", TargetURL: "http://hooks.example.com/x",
		EventTypes: []string{"db.record.update"}, SecretRef: "env:AEGIS_HOOK_SECRET", CreatedBy: "usr_alice",
	}); !errors.Is(err, ErrSSRFBlocked) {
		t.Fatalf("must block non-https registration: %v", err)
	}
	dto, err := svc.Register(ctx, principal("ws_a"), RegisterInput{
		WorkspaceID: "ws_a", TargetURL: "https://hooks.example.com/aegis",
		EventTypes: []string{"db.record.update"}, SecretRef: "env:AEGIS_HOOK_SECRET", CreatedBy: "usr_alice",
	})
	if err != nil || !dto.HasSecret {
		t.Fatalf("register: %+v err=%v", dto, err)
	}
	if _, err := svc.Store.Get(ctx, "ws_a", dto.ID); err != nil {
		t.Fatal(err)
	}

	results := svc.Deliver(ctx, Event{
		WorkspaceID: "ws_a", Type: "db.record.update", DeliveryID: "dlv_f21_1",
		Payload: map[string]any{"email": "alice@example.com", "token": "ghp_abcdefghijklmnop123456", "title": "ok"},
	})
	if len(results) != 1 || !results[0].OK || results[0].Attempts != 3 {
		t.Fatalf("delivery: %+v", results)
	}
	if len(slept) != 2 || slept[0] != 100*time.Millisecond || slept[1] != 200*time.Millisecond {
		t.Fatalf("backoff not exponential: %+v", slept)
	}
	if len(doer.reqs) != 3 {
		t.Fatalf("expected 3 HTTP attempts, got %d", len(doer.reqs))
	}
	first := doer.reqs[0]
	if strings.Contains(first.body, "alice@example.com") || strings.Contains(first.body, "ghp_abcdefghijklmnop123456") {
		t.Fatalf("payload not redacted: %s", first.body)
	}
	verifier, err := integration.NewVerifier(integration.SchemeAegisV1, []byte("whsec_f21SigningSecret123"))
	if err != nil {
		t.Fatal(err)
	}
	verifyHeaders := http.Header{}
	verifyHeaders.Set(SignatureHeader, first.signature)
	if err := verifier.Verify(verifyHeaders, []byte(first.body), nil); err != nil {
		t.Fatalf("HMAC signature invalid: %v (sig=%s)", err, first.signature)
	}
	if first.delivery != "dlv_f21_1" || first.event != "db.record.update" {
		t.Fatalf("headers missing: %+v", first)
	}

	// Persistent failure -> 5 attempts, exponential backoff 100,200,400,800.
	doer.failN = 10
	slept = nil
	results = svc.Deliver(ctx, Event{WorkspaceID: "ws_a", Type: "db.record.update"})
	if len(results) != 1 || results[0].OK || results[0].Attempts != MaxAttempts {
		t.Fatalf("expected %d attempts: %+v", MaxAttempts, results)
	}
	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 800 * time.Millisecond}
	for i, d := range want {
		if slept[i] != d {
			t.Fatalf("backoff[%d]=%v want %v", i, slept[i], d)
		}
	}
}

func TestValidateWorkflowGraphRejectsCycle(t *testing.T) {
	if err := ValidateWorkflowGraph(map[string][]string{"a": {"b"}, "b": {"c"}}); err != nil {
		t.Fatalf("acyclic graph rejected: %v", err)
	}
	if err := ValidateWorkflowGraph(map[string][]string{"a": {"b"}, "b": {"a"}}); err == nil {
		t.Fatal("cyclic graph must be rejected")
	}
	svc := &Service{
		Store: NewMemoryStore(),
		Guard: &Guard{Resolve: func(_ context.Context, _ string) ([]net.IP, error) {
			return []net.IP{net.ParseIP("93.184.216.34")}, nil
		}},
	}
	if _, err := svc.Register(context.Background(), principal("ws_a"), RegisterInput{
		WorkspaceID:   "ws_a",
		TargetURL:     "https://hooks.example.com/aegis",
		EventTypes:    []string{"db.record.update"},
		SecretRef:     "env:AEGIS_HOOK_SECRET",
		CreatedBy:     "usr_alice",
		WorkflowEdges: map[string][]string{"step1": {"step2"}, "step2": {"step1"}},
	}); !errors.Is(err, ErrInvalidInput) {
		t.Fatalf("expected ErrInvalidInput on cyclic workflow edges, got %v", err)
	}
}

func TestService_DoerDoesNotFollowRedirects(t *testing.T) {
	svc := &Service{}
	client, ok := svc.doer().(*http.Client)
	if !ok || client == nil {
		t.Fatalf("expected *http.Client from default doer")
	}
	if client.CheckRedirect == nil {
		t.Fatal("expected CheckRedirect to be configured")
	}
	if err := client.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect err = %v, want http.ErrUseLastResponse", err)
	}
}
