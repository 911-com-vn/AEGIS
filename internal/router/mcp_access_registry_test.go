package router

import (
	"testing"
)

func TestMCPRegistry_RenderEngineConfigForAgent_RespectsACLAndRestrictions(t *testing.T) {
	reg := NewMCPServerRegistry()
	_ = reg.Upsert(MCPServerSpec{
		Name: "docs", Transport: "http", URL: "https://mcp.local/docs", Enabled: true,
	})
	_ = reg.Upsert(MCPServerSpec{
		Name: "admin_db", Transport: "stdio", Command: "mcp-pg", Enabled: true,
	})
	_ = reg.Upsert(MCPServerSpec{
		Name: "restricted", Transport: "http", URL: "https://mcp.local/r", Enabled: true,
		ToolDenylist: []string{"delete_all"},
	})
	_ = reg.Upsert(MCPServerSpec{
		Name: "disabled", Transport: "http", URL: "https://mcp.local/d", Enabled: false,
	})

	access := NewMCPAccessStore()
	access.Set("worker_readonly", "admin_db", false)
	access.Set("worker_admin", "admin_db", true)

	// Unconfigured agent gets docs + admin_db, never restricted or disabled.
	cfgUnconf := reg.RenderEngineConfigForAgent("claude", "worker_new", access)
	if _, ok := cfgUnconf.MCPServers["docs"]; !ok {
		t.Fatal("expected docs for unconfigured agent")
	}
	if _, ok := cfgUnconf.MCPServers["admin_db"]; !ok {
		t.Fatal("expected admin_db for unconfigured agent (default allow)")
	}
	if _, ok := cfgUnconf.MCPServers["restricted"]; ok {
		t.Fatal("expected restricted server to be blocked (Orca #41)")
	}
	if _, ok := cfgUnconf.MCPServers["disabled"]; ok {
		t.Fatal("expected disabled server to be omitted")
	}

	// Explicitly denied agent loses admin_db, keeps docs.
	cfgRO := reg.RenderEngineConfigForAgent("acp", "worker_readonly", access)
	if _, ok := cfgRO.MCPServers["admin_db"]; ok {
		t.Fatal("expected admin_db to be blocked for worker_readonly")
	}
	if _, ok := cfgRO.MCPServers["docs"]; !ok {
		t.Fatal("expected docs for worker_readonly")
	}

	// Explicitly allowed agent keeps admin_db.
	cfgAdmin := reg.RenderEngineConfigForAgent("codex", "worker_admin", access)
	if _, ok := cfgAdmin.MCPServers["admin_db"]; !ok {
		t.Fatal("expected admin_db for worker_admin")
	}
}

func TestMCPAccessStore_HydrateAndListAll(t *testing.T) {
	called := 0
	s := NewMCPAccessStore()
	s.SetPersistence(func(agentID, serverName string, allowed bool) error {
		called++
		return nil
	})
	s.Hydrate("b", "s1", true)
	s.Hydrate("a", "s2", false)
	if called != 0 {
		t.Fatalf("Hydrate must not invoke persistence callback, got %d calls", called)
	}
	s.Set("a", "s1", true)
	if called != 1 {
		t.Fatalf("Set must invoke persistence callback once, got %d", called)
	}
	all := s.ListAll()
	if len(all) != 3 {
		t.Fatalf("expected 3 grants, got %d", len(all))
	}
	if all[0].AgentID != "a" || all[0].ServerName != "s1" || !all[0].Allowed {
		t.Fatalf("unexpected sorted grant[0]: %+v", all[0])
	}
}
