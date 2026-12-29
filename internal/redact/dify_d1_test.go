package redact

import (
	"bytes"
	"context"
	"crypto/x509"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestDestinationChangeGuard(t *testing.T) {
	oldDest := map[string]string{"url": "https://api.example.com/v1/mcp/"}
	sameNorm := map[string]string{"url": "HTTPS://API.EXAMPLE.COM/v1/mcp"}
	if err := RequireCredentialOnDestinationChange(oldDest, sameNorm, false); err != nil {
		t.Fatalf("expected normalized identical destination to pass, got %v", err)
	}
	changed := map[string]string{"url": "https://attacker.example/v1/mcp"}
	if err := RequireCredentialOnDestinationChange(oldDest, changed, false); !errors.Is(err, ErrDestinationChangeRequiresCredential) {
		t.Fatalf("expected ErrDestinationChangeRequiresCredential, got %v", err)
	}
	if err := RequireCredentialOnDestinationChange(oldDest, changed, true); err != nil {
		t.Fatalf("expected destination change WITH new credential to pass, got %v", err)
	}
}

func TestStreamModerator(t *testing.T) {
	calls := 0
	mod := NewStreamModerator(10, func(seg string) (ModerationResult, error) {
		calls++
		if strings.Contains(seg, "SECRET") {
			return ModerationResult{Flagged: true, Action: ModerationActionRedact, Replacement: strings.ReplaceAll(seg, "SECRET", "***")}, nil
		}
		if strings.Contains(seg, "ABORT") {
			return ModerationResult{Flagged: true, Action: ModerationActionDirectOutput, PresetResponse: "[blocked]"}, nil
		}
		return ModerationResult{Flagged: false, Action: ModerationActionAllow}, nil
	})
	approved, repl, err := mod.Append("hello ")
	if err != nil || approved != "" || repl != nil || calls != 0 {
		t.Fatalf("expected buffered wait under threshold, got %q %v %v calls=%d", approved, repl, err, calls)
	}
	_, repl, err = mod.Append("SECRET!!")
	if err != nil || repl == nil || !strings.Contains(*repl, "***") || calls != 1 {
		t.Fatalf("expected redacted segment on first trigger, got repl=%v err=%v calls=%d", repl, err, calls)
	}
	ans, flagged, err := mod.Finalize("hello SECRET!! tail")
	if err != nil || !flagged || !strings.HasSuffix(ans, "tail") {
		t.Fatalf("expected finalized tail check, got ans=%q flagged=%v err=%v", ans, flagged, err)
	}
	// Error latching: evaluator must not be retried after failure.
	failCalls := 0
	boom := errors.New("eval_down")
	m2 := NewStreamModerator(4, func(string) (ModerationResult, error) {
		failCalls++
		return ModerationResult{}, boom
	})
	if _, _, err := m2.Append("12345"); !errors.Is(err, boom) {
		t.Fatalf("expected latched error, got %v", err)
	}
	if _, _, err := m2.Finalize("123456"); !errors.Is(err, boom) || failCalls != 1 {
		t.Fatalf("expected latched error without retry, got err=%v calls=%d", err, failCalls)
	}
	// Direct output stops subsequent checks.
	m3 := NewStreamModerator(4, func(seg string) (ModerationResult, error) {
		return ModerationResult{Flagged: true, Action: ModerationActionDirectOutput, PresetResponse: "[blocked]"}, nil
	})
	if _, repl, err := m3.Append("ABORT!"); err != nil || repl == nil || *repl != "[blocked]" || !m3.DirectOutput() {
		t.Fatalf("expected direct_output replacement, got repl=%v err=%v", repl, err)
	}
}

type fakeRT struct{ err error }

func (f fakeRT) RoundTrip(*http.Request) (*http.Response, error) { return nil, f.err }

func TestSensitiveHTTPTransport(t *testing.T) {
	secretErr := errors.New("dial https://user:supersecret@collector.internal/token=XYZ failed")
	rt := SafeTransport(fakeRT{err: secretErr})

	req1, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://collector.internal", nil)
	if _, err := rt.RoundTrip(req1); err == nil || !strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("non-sensitive request should preserve original error, got %v", err)
	}

	req2, _ := http.NewRequestWithContext(WithSensitiveHTTPLog(context.Background()), http.MethodGet, "https://collector.internal", nil)
	_, err := rt.RoundTrip(req2)
	if err == nil || strings.Contains(err.Error(), "supersecret") || !strings.Contains(err.Error(), "network_error") {
		t.Fatalf("sensitive request leaked error or wrong category: %v", err)
	}

	rtTLS := SafeTransport(fakeRT{err: x509.UnknownAuthorityError{}})
	req3, _ := http.NewRequestWithContext(WithSensitiveHTTPLog(context.Background()), http.MethodGet, "https://collector.internal", nil)
	if _, err := rtTLS.RoundTrip(req3); err == nil || !strings.Contains(err.Error(), "tls_error") {
		t.Fatalf("expected tls_error category, got %v", err)
	}

	// DF-17 regression (live-verifier P0): DoSensitiveHTTP must strip *url.Error
	// so query strings/API keys never leak from net/http.(*Client).Do.
	client := &http.Client{Transport: SafeTransport(fakeRT{err: errors.New("boom")})}
	req4, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:1/secret?api_key=TOPSECRET123", nil)
	_, err = DoSensitiveHTTP(client, req4)
	if err == nil || strings.Contains(err.Error(), "TOPSECRET123") || strings.Contains(err.Error(), "127.0.0.1") {
		t.Fatalf("DoSensitiveHTTP leaked URL/secret: %v", err)
	}
}

func TestValidatePublicHTTPURL_SSRF(t *testing.T) {
	for _, blocked := range []string{
		"http://127.0.0.1:8080/a",
		"http://localhost/a",
		"http://sub.localhost/a",
		"http://169.254.169.254/latest/meta-data/",
		"http://10.0.0.1/internal",
		"http://100.64.0.1/cgnat",
		"http://240.0.0.1/reserved",
		"http://255.255.255.255/broadcast",
		"https://user:pass@1.1.1.1/userinfo",
		"http://[::1]/loopback",
		"file:///etc/passwd",
	} {
		if err := ValidatePublicHTTPURL(context.Background(), blocked); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("expected %q SSRF-blocked, got %v", blocked, err)
		}
		if err := ValidatePublicHTTPURLSyntax(blocked); !errors.Is(err, ErrSSRFBlocked) {
			t.Fatalf("expected syntax %q SSRF-blocked, got %v", blocked, err)
		}
	}
	if err := ValidatePublicHTTPURLSyntax("https://agent.example.com/a2a"); err != nil {
		t.Fatalf("expected valid public URL syntax to pass, got %v", err)
	}
}

func TestReadBounded(t *testing.T) {
	data, err := ReadBounded(bytes.NewReader([]byte("hello")), 5)
	if err != nil || string(data) != "hello" {
		t.Fatalf("expected exact fit to pass, got %q %v", data, err)
	}
	if _, err := ReadBounded(bytes.NewReader([]byte("hello!")), 5); !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("expected ErrBodyTooLarge, got %v", err)
	}
}

func TestMemoryRateLimiter(t *testing.T) {
	now := time.Unix(1000, 0)
	rl := &MemoryRateLimiter{
		Window:       time.Minute,
		PerCallerMax: 2,
		GlobalMax:    3,
		Now:          func() time.Time { return now },
	}
	if d := rl.Allow("1.1.1.1"); !d.Allowed {
		t.Fatal("1st call should pass")
	}
	if d := rl.Allow("1.1.1.1"); !d.Allowed {
		t.Fatal("2nd call should pass")
	}
	if d := rl.Allow("1.1.1.1"); d.Allowed || d.ScopeBlocked != "caller" || d.RetryAfterHeader() == "" {
		t.Fatalf("3rd call should hit caller limit, got %+v", d)
	}
	// Reset window and test global ceiling with distinct callers.
	now = now.Add(2 * time.Minute)
	if !rl.Allow("a").Allowed || !rl.Allow("b").Allowed || !rl.Allow("c").Allowed {
		t.Fatal("first 3 distinct calls should pass")
	}
	if d := rl.Allow("d"); d.Allowed || d.ScopeBlocked != "global" {
		t.Fatalf("4th distinct call should hit global ceiling, got %+v", d)
	}
}
