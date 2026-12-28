package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestChatConnectors_SignatureAndCommandParsing(t *testing.T) {
	secret := []byte("super-secret-token")
	h := http.Header{}
	h.Set("X-Telegram-Bot-Api-Secret-Token", "super-secret-token")
	if !VerifyChatConnectorSignature("telegram", h, []byte(`{}`), secret) {
		t.Fatal("expected valid telegram secret header")
	}

	body := []byte(`{"content":"/approve apr_42 looks good"}`)
	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	dh := http.Header{}
	dh.Set("X-AEGIS-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	if !VerifyChatConnectorSignature("discord", dh, body, secret) {
		t.Fatal("expected valid discord HMAC signature")
	}
	if VerifyChatConnectorSignature("discord", dh, []byte(`tampered`), secret) {
		t.Fatal("tampered body must fail verification")
	}

	cmd := ParseChatConnectorCommand("telegram", "chat_1", "usr_1", "/approve apr_42 ship it")
	if cmd.Action != "approve" || cmd.ApprovalID != "apr_42" || cmd.Text != "ship it" {
		t.Fatalf("unexpected parsed command: %+v", cmd)
	}
}
