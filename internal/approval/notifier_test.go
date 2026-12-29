package approval

import (
    "context"
    "encoding/json"
    "net/http"
    "net/http/httptest"
    "sync/atomic"
    "testing"
)

func TestWebhookNotifierSignsBody(t *testing.T) {
    secret := []byte("test-secret")
    var recCode int
    srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        recCode = 200
        _, _ = w.Write([]byte("ok"))
    }))
    defer srv.Close()
    n := NewWebhookNotifier(secret, map[string]string{"ws_a": srv.URL})
    body, _ := json.Marshal(map[string]string{"event": "approval.create", "id": "apr_1"})
    if err := n.Send(context.Background(), "ws_a", "approval.create", body); err != nil {
        t.Fatalf("Send: %v", err)
    }
    if recCode != 200 {
        t.Errorf("code: got %d", recCode)
    }
}

func TestWebhookNotifierVerifiesHMAC(t *testing.T) {
    secret := []byte("test-secret")
    n := NewWebhookVerifier(secret)
    body := []byte(`{"event":"x"}`)
    sig := n.Sign(body)
    if !n.Verify(body, sig) {
        t.Error("Verify: expected true for matching sig")
    }
    tampered := []byte(`{"event":"X"}`)
    if n.Verify(tampered, sig) {
        t.Error("Verify: expected false for tampered body")
    }
}

func TestEmailNotifierDevModeNoop(t *testing.T) {
    n := NewEmailNotifier("")
    if err := n.Send(context.Background(), "ws_a", "approval.create", []byte("{}")); err != nil {
        t.Errorf("Send: dev mode should not error: %v", err)
    }
}

func TestNotifierInterfaceImplemented(t *testing.T) {
    var _ Notifier = NewWebhookNotifier(nil, nil)
    var _ Notifier = NewEmailNotifier("")
}

func TestWebhookNotifierBlocksRedirectsAndMetadataSSRF(t *testing.T) {
    var redirectHits atomic.Int32
    sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        redirectHits.Add(1)
        w.WriteHeader(http.StatusOK)
    }))
    defer sink.Close()

    redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
        http.Redirect(w, r, sink.URL+"/steal", http.StatusFound)
    }))
    defer redirector.Close()

    n := NewWebhookNotifier([]byte("hmac-secret"), map[string]string{
        "ws_redir": redirector.URL,
        "ws_meta":  "http://169.254.169.254/latest/meta-data/",
        "ws_user":  "http://user:pass@127.0.0.1:80/hook",
    })
    if err := n.Send(context.Background(), "ws_redir", "approval.create", []byte(`{}`)); err != nil {
        t.Fatalf("redirecting webhook returned unexpected transport error: %v", err)
    }
    if redirectHits.Load() != 0 {
        t.Fatalf("WebhookNotifier followed 302 redirect (%d hits), leaking HMAC signature", redirectHits.Load())
    }
    if err := n.Send(context.Background(), "ws_meta", "approval.create", []byte(`{}`)); err == nil {
        t.Fatal("expected cloud metadata webhook URL blocked")
    }
    if err := n.Send(context.Background(), "ws_user", "approval.create", []byte(`{}`)); err == nil {
        t.Fatal("expected userinfo webhook URL blocked")
    }
}
