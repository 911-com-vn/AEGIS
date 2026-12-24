package router

import (
	"strings"
	"testing"
)

func TestGitHubCompactAndPluginConsent(t *testing.T) {
	out := CompactGitHubItem(map[string]any{"number": 42, "title": "Fix", "body": strings.Repeat("a", 3000), "noise": "drop"})
	if _, has := out["noise"]; has {
		t.Fatal("noise field should be dropped")
	}
	if len(out["body"].(string)) != 2000 {
		t.Fatalf("expected compacted body=2000, got %d", len(out["body"].(string)))
	}
	c := NewPluginConsentStore()
	if c.CanActivate("p1", "1.0.0") {
		t.Fatal("must require consent")
	}
	c.Grant("p1", "1.0.0")
	if !c.CanActivate("p1", "1.0.0") || c.CanActivate("p1", "2.0.0") {
		t.Fatal("consent must match exact version")
	}
}
