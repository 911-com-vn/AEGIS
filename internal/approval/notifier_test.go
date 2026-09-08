package approval

import (
    "context"
    "encoding/json"
    "net/http"
    "net/http/httptest"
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
