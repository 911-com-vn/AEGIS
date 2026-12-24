package router

import (
	"testing"
	"time"
)

func TestMCPAccessAndOAuthProxy(t *testing.T) {
	a := NewMCPAccessStore()
	if a.Allowed("agent_1", "github") {
		t.Fatal("default should deny")
	}
	a.Set("agent_1", "github", true)
	if !a.Allowed("agent_1", "github") {
		t.Fatal("expected granted")
	}

	p := NewOAuthProxyStore()
	now := time.Now()
	p.Put(ProxyOAuthToken{Server: "github", AccountID: "u1", AccessToken: "tok", ExpiresAt: now.Add(5 * time.Minute)})
	if tok, ok := p.GetFresh("github", "u1", time.Minute, now); !ok || tok.AccessToken != "tok" {
		t.Fatalf("expected fresh token, got %+v %v", tok, ok)
	}
	if _, ok := p.GetFresh("github", "u1", time.Minute, now.Add(4*time.Minute+30*time.Second)); ok {
		t.Fatal("token within skew window must be treated as stale")
	}
}
