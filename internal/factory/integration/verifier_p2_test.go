package integration

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSchemeForSourceAndVerifyFourNewProviders(t *testing.T) {
	secret := []byte("top-secret-key")
	body := []byte(`{"event":"test"}`)

	mac := hmac.New(sha256.New, secret)
	mac.Write(body)
	hexSig := hex.EncodeToString(mac.Sum(nil))
	b64Sig := base64.StdEncoding.EncodeToString(mac.Sum(nil))

	cases := []struct {
		source string
		hdr    http.Header
	}{
		{"gitlab", http.Header{"X-Gitlab-Token": {string(secret)}}},
		{"azure_devops", http.Header{"X-Ado-Signature": {"sha256=" + hexSig}}},
		{"jira", http.Header{"X-Hub-Signature": {"sha256=" + hexSig}}},
		{"teams", http.Header{"Authorization": {"HMAC " + b64Sig}}},
		{"microsoft_teams", http.Header{"Authorization": {"HMAC " + b64Sig}}},
	}

	for _, tc := range cases {
		scheme, ok := SchemeForSource(tc.source)
		if !ok {
			t.Fatalf("SchemeForSource(%q) = false, want true", tc.source)
		}
		v, err := NewVerifier(scheme, secret)
		if err != nil {
			t.Fatalf("NewVerifier(%q): %v", scheme, err)
		}
		if err := v.Verify(tc.hdr, body, nil); err != nil {
			t.Errorf("Verify(%q) failed: %v", tc.source, err)
		}
		if err := v.Verify(http.Header{}, body, nil); err == nil {
			t.Errorf("Verify(%q) accepted missing signature", tc.source)
		}
	}
}

func TestGitHubReplyDoesNotEscapeRepoSlash(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.EscapedPath()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"html_url":"https://github.com/acme/widget/issues/7#issuecomment-1"}`))
	}))
	defer srv.Close()

	t.Setenv("AEGIS_GITHUB_TOKEN", "ghs_test_token")
	adapter := &GitHubAdapter{outbound: &OutboundHTTP{Transport: srv.Client(), BaseURL: srv.URL}}
	_, err := adapter.Reply(context.Background(), ReplyTarget{Repo: "acme/widget", Number: 7}, OutboundMessage{Body: "hello"})
	if err != nil {
		t.Fatalf("Reply: %v", err)
	}
	if gotPath != "/repos/acme/widget/issues/7/comments" {
		t.Fatalf("escaped path = %q, want /repos/acme/widget/issues/7/comments", gotPath)
	}
}
