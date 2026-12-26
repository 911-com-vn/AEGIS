package approval

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A receiver checks the header against one "v1=<hex>".
func TestWebhookNotifierSignatureHeaderVerifies(t *testing.T) {
	secret := []byte("test-secret")
	var header string
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		header = r.Header.Get("X-AEGIS-Signature")
		body, _ = io.ReadAll(r.Body)
	}))
	defer srv.Close()
	n := NewWebhookNotifier(secret, map[string]string{"ws_a": srv.URL})
	if err := n.Send(t.Context(), "ws_a", "approval.pending", []byte(`{"id":"apr_1"}`)); err != nil {
		t.Fatal(err)
	}
	if !NewWebhookVerifier(secret).Verify(body, header) {
		t.Fatalf("signature header %q does not verify", header)
	}
}
