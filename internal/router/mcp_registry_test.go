package router

import "testing"

func TestMCPServerRegistryMaskingAndEngineRender(t *testing.T) {
	reg := NewMCPServerRegistry()
	err := reg.Upsert(MCPServerSpec{
		Name:      "github",
		Transport: "http",
		URL:       "https://api.example.com/mcp",
		Headers:   map[string]string{"Authorization": "Bearer super-secret"},
		Env:       map[string]string{"GH_TOKEN": "ghp_123"},
		Enabled:   true,
	})
	if err != nil {
		t.Fatalf("upsert github: %v", err)
	}
	err = reg.Upsert(MCPServerSpec{
		Name:      "disabled-srv",
		Transport: "stdio",
		Command:   "mcp-foo",
		Enabled:   false,
	})
	if err != nil {
		t.Fatalf("upsert disabled: %v", err)
	}

	masked := reg.List(false)
	if len(masked) != 2 {
		t.Fatalf("want 2 servers, got %d", len(masked))
	}
	if masked[1].Headers["Authorization"] != MaskedMCPSecret {
		t.Fatalf("expected masked header, got %q", masked[1].Headers["Authorization"])
	}
	if masked[1].Env["GH_TOKEN"] != MaskedMCPSecret {
		t.Fatalf("expected masked env, got %q", masked[1].Env["GH_TOKEN"])
	}

	cfg := reg.RenderEngineConfig("opencode")
	if cfg.Engine != "opencode" || len(cfg.MCPServers) != 1 {
		t.Fatalf("unexpected render: %+v", cfg)
	}
	if cfg.MCPServers["github"].Headers["Authorization"] != "Bearer super-secret" {
		t.Fatalf("engine render must inject unmasked secret")
	}
}
