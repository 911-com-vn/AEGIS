package config

import "testing"

func TestReleaseAssetPolicy(t *testing.T) {
	p := NewReleaseAssetPolicy()
	if ok, _ := p.IsAllowed("agy", "1.6.3"); !ok {
		t.Fatal("expected allowed by default")
	}
	p.Revoke("opencode", "2.3.1", "broken json-rpc")
	if ok, r := p.IsAllowed("opencode", "2.3.1"); ok || r == "" {
		t.Fatalf("expected revoked, got %v %q", ok, r)
	}
}
