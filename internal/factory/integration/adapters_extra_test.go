package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"testing"
)

func TestExtraAdaptersRegisteredAndVerify(t *testing.T) {
	reg := NewRegistry(&OutboundHTTP{}, nil)
	for _, src := range []string{"gitlab", "azure_devops", "teams", "microsoft_teams", "jira"} {
		a, err := reg.Get(src)
		if err != nil || a == nil {
			t.Fatalf("expected adapter for %s, got err=%v", src, err)
		}
	}

	secret := []byte("hook-secret")
	body := []byte(`{"id":"1"}`)

	// GitLab
	gl, _ := reg.Get("gitlab")
	h := http.Header{}
	h.Set("X-Gitlab-Token", "hook-secret")
	if !gl.Verify(h, body, secret) {
		t.Fatal("gitlab Verify should pass")
	}

	// ADO & Jira SHA-256 HMAC
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(body)
	sigHex := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	ado, _ := reg.Get("azure_devops")
	ah := http.Header{}
	ah.Set("X-ADO-Signature", sigHex)
	if !ado.Verify(ah, body, secret) {
		t.Fatal("azure_devops Verify should pass")
	}
	jira, _ := reg.Get("jira")
	jh := http.Header{}
	jh.Set("X-Hub-Signature", sigHex)
	if !jira.Verify(jh, body, secret) {
		t.Fatal("jira Verify should pass")
	}

	// Teams base64 HMAC
	teams, _ := reg.Get("teams")
	th := http.Header{}
	th.Set("Authorization", "HMAC "+base64.StdEncoding.EncodeToString(mac.Sum(nil)))
	if !teams.Verify(th, body, secret) {
		t.Fatal("teams Verify should pass")
	}
}
