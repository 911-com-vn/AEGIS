package worker

import (
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestMCPServerDefs_PrecedenceFactoryDefaultsWorker(t *testing.T) {
	factoryMCP := map[string]definition.MCPServerEntry{
		"shared":  {URL: "https://factory.local/shared"},
		"git":     {Command: "git-mcp", Args: []string{"--ro"}},
		"onlyfac": {URL: "https://factory.local/only"},
	}
	wd := &definition.WorkerDefaults{
		MCPServers: map[string]definition.MCPServerEntry{
			"shared": {URL: "https://defaults.local/shared"},
			"git":    {Command: "git-mcp", Args: []string{"--rw"}},
		},
	}
	w := definition.Worker{
		Name: "coder",
		MCPServers: map[string]definition.MCPServerEntry{
			"shared": {URL: "https://worker.local/shared"},
		},
	}

	defs := mcpServerDefs(factoryMCP, wd, w)
	if defs["shared"].URL != "https://worker.local/shared" {
		t.Fatalf("worker must override defaults/factory, got %q", defs["shared"].URL)
	}
	if len(defs["git"].Args) != 1 || defs["git"].Args[0] != "--rw" {
		t.Fatalf("defaults must override factory, got %v", defs["git"].Args)
	}
	if defs["onlyfac"].URL != "https://factory.local/only" {
		t.Fatalf("factory entry must be inherited, got %q", defs["onlyfac"].URL)
	}

	names := mcpServerNames(defs)
	if len(names) != 3 || names[0] != "git" || names[1] != "onlyfac" || names[2] != "shared" {
		t.Fatalf("unexpected sorted names: %v", names)
	}

	norm := NormalizeMCPServerDefs(defs)
	gitSpec, ok := norm["git"].(map[string]any)
	if !ok || gitSpec["transport"] != "stdio" || gitSpec["command"] != "git-mcp" {
		t.Fatalf("unexpected normalized stdio spec: %#v", norm["git"])
	}
	sharedSpec, ok := norm["shared"].(map[string]any)
	if !ok || sharedSpec["transport"] != "http" || sharedSpec["url"] != "https://worker.local/shared" {
		t.Fatalf("unexpected normalized http spec: %#v", norm["shared"])
	}
}
