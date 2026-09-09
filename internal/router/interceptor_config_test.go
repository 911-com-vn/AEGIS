package router

import (
	"os"
	"path/filepath"
	"testing"
)

func writePolicy(t *testing.T, content string) string {
	t.Helper()
	dir := t.TempDir()
	p := filepath.Join(dir, "aegis_interceptors.yaml")
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadInterceptorPolicy(t *testing.T) {
	p := writePolicy(t, "version: 1\nhooks:\n  - id: block-secret\n    event: PreToolUse\n    hook: scan-secret\n")
	pol, err := LoadInterceptorPolicy(p)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if pol.Version != 1 || len(pol.Hooks) != 1 {
		t.Fatalf("unexpected policy: %+v", pol)
	}
	if pol.Hooks[0].Hook != "scan-secret" {
		t.Fatalf("unexpected hook: %+v", pol.Hooks[0])
	}
}

func TestLoadInterceptorPolicyErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"bad version", "version: 0\nhooks: []"},
		{"missing hook fields", "version: 1\nhooks:\n  - id: x\n    event: PreToolUse\n"},
		{"invalid yaml", "version: [unclosed"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := writePolicy(t, tc.content)
			if _, err := LoadInterceptorPolicy(p); err == nil {
				t.Fatalf("expected error for %q", tc.name)
			}
		})
	}
}
