package externalagent

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/aegis/aegis/internal/redact"
)

func TestExternalAgentLifecycleFactsUsageAndTombstones(t *testing.T) {
	// Disabled blocks new admission, DrainWhileDisabled still allows reconcile.
	disabled := NewService(RuntimeFlags{Enabled: false, DrainWhileDisabled: true})
	if disabled.Flags.AllowNewAdmission() || !disabled.Flags.AllowReconcile() {
		t.Fatal("unexpected drain-while-disabled semantics")
	}
	if _, _, err := disabled.Create("ws_1", "Ext", "https://a.example", "none", "", "usr_1"); !errors.Is(err, ErrDisabled) {
		t.Fatalf("expected ErrDisabled, got %v", err)
	}

	svc := NewService(RuntimeFlags{Enabled: true})
	h, rev1, err := svc.Create("ws_1", "Ext", "https://a.example", "bearer", "vault:a", "usr_1")
	if err != nil || rev1.RevisionNo != 1 || h.BindingEpoch != 1 {
		t.Fatalf("unexpected create: %+v %+v %v", h, rev1, err)
	}

	// DF-14: changing endpoint URL without fresh credential fails closed.
	if _, _, err := svc.SaveConnection(h.ID, 1, "https://evil.example", "bearer", "", "usr_2"); !errors.Is(err, redact.ErrDestinationChangeRequiresCredential) {
		t.Fatalf("expected ErrDestinationChangeRequiresCredential, got %v", err)
	}

	// Valid save increments revision.
	h2, rev2, err := svc.SaveConnection(h.ID, 1, "https://b.example", "bearer", "vault:b", "usr_2")
	if err != nil || rev2.RevisionNo != 2 || h2.ActiveRevisionNo != 2 {
		t.Fatalf("unexpected save: %+v %+v %v", h2, rev2, err)
	}

	// DF-11: stale revision returns ErrRevisionConflict (HTTP 409).
	if _, _, err := svc.SaveConnection(h.ID, 1, "https://c.example", "bearer", "vault:c", "usr_3"); !errors.Is(err, ErrRevisionConflict) {
		t.Fatalf("expected ErrRevisionConflict, got %v", err)
	}

	// DF-12: Rebind always increments binding_epoch (A -> B -> A).
	hr, err := svc.Rebind(h.ID)
	if err != nil || hr.BindingEpoch != 2 {
		t.Fatalf("expected binding_epoch=2, got %+v %v", hr, err)
	}

	// DF-12: Unknown submission without remote_task_id cannot auto-retry.
	if err := CanRetrySend(Invocation{LocalWaitState: WaitUnknown}); !errors.Is(err, ErrUnknownNoRetry) {
		t.Fatalf("expected ErrUnknownNoRetry, got %v", err)
	}

	// DF-13: Honest usage rollup (0 vs nil).
	z := 0
	ten := 10
	if got := RollupTokens([]Invocation{{InputTokens: &z, OutputTokens: &z}}); got == nil || *got != 0 {
		t.Fatalf("expected known zero rollup, got %v", got)
	}
	if got := RollupTokens([]Invocation{{InputTokens: &ten, OutputTokens: &z}, {InputTokens: nil, OutputTokens: &z}}); got != nil {
		t.Fatalf("expected nil rollup when any attempt is unreported, got %d", *got)
	}

	// DF-12: Tombstone prevents late callbacks after delete.
	if err := svc.Delete(h.ID); err != nil {
		t.Fatalf("delete failed: %v", err)
	}
	if err := svc.HandleLateCallback(h.ID, "inv_1", "completed"); !errors.Is(err, ErrTombstoned) {
		t.Fatalf("expected ErrTombstoned on late callback, got %v", err)
	}

	// DF-11 regression (live-verifier P1): loopback SSRF MUST be blocked by default.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/.well-known/agent.json" {
			http.Error(w, "bad", http.StatusMethodNotAllowed)
			return
		}
		_, _ = w.Write([]byte(`{"name":"demo-a2a","version":"1.0"}`))
	}))
	defer srv.Close()
	if _, err := svc.VerifyAgentCard(context.Background(), srv.URL); !errors.Is(err, redact.ErrSSRFBlocked) {
		t.Fatalf("expected SSRF block on loopback by default, got %v", err)
	}
	svc.AllowPrivateForTest = true
	svc.Client = srv.Client()
	card, err := svc.VerifyAgentCard(context.Background(), srv.URL)
	if err != nil || card["name"] != "demo-a2a" {
		t.Fatalf("verify card failed with test opt-in: %+v %v", card, err)
	}
	// Invalid auth_kind must fail closed.
	if _, _, err := svc.Create("ws_1", "Bad", "https://a.example", "magic", "", "usr_1"); err == nil {
		t.Fatal("expected invalid auth_kind rejected")
	}
}

func TestExternalAgentCreateAndSaveRejectSSRFAndPlaintextSecretRef(t *testing.T) {
	svc := NewService(RuntimeFlags{Enabled: true})
	for _, badURL := range []string{
		"http://169.254.169.254/latest/meta-data/",
		"http://127.0.0.1:8080/a2a",
		"http://100.64.0.1/cgnat",
		"https://user:pass@agent.example.com/a2a",
		"file:///etc/passwd",
	} {
		if _, _, err := svc.Create("ws_1", "Bad", badURL, "none", "", "usr_1"); !errors.Is(err, redact.ErrSSRFBlocked) {
			t.Fatalf("expected Create(%q) blocked with ErrSSRFBlocked, got %v", badURL, err)
		}
	}
	// Raw plaintext secret_ref must be rejected (only vault:/env:/kms: allowed).
	if _, _, err := svc.Create("ws_1", "BadCred", "https://agent.example.com", "bearer", "sk-live-raw-plaintext", "usr_1"); err == nil {
		t.Fatal("expected raw plaintext secret_ref rejected on Create")
	}
	h, _, err := svc.Create("ws_1", "Good", "https://agent.example.com", "bearer", "vault:ext/tok", "usr_1")
	if err != nil {
		t.Fatalf("valid Create failed: %v", err)
	}
	if _, _, err := svc.SaveConnection(h.ID, 1, "http://169.254.169.254/", "bearer", "vault:ext/tok2", "usr_1"); !errors.Is(err, redact.ErrSSRFBlocked) {
		t.Fatalf("expected SaveConnection metadata URL blocked, got %v", err)
	}
	if _, _, err := svc.SaveConnection(h.ID, 1, "https://agent2.example.com", "bearer", "raw-token-no-prefix", "usr_1"); err == nil {
		t.Fatal("expected SaveConnection plaintext secret_ref rejected")
	}
}
