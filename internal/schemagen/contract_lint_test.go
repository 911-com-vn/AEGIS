package schemagen

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestDifyContractAndRuleParity verifies DF-25 (contract-first check) and
// DF-19 (presence of R37..R42 load-bearing rules & backing test files).
func TestDifyContractAndRuleParity(t *testing.T) {
	root := filepath.Join("..", "..")
	rulesPath := filepath.Join(root, "docs", "architecture", "load-bearing-rules.md")
	data, err := os.ReadFile(rulesPath)
	if err != nil {
		t.Fatalf("read load-bearing-rules.md: %v", err)
	}
	content := string(data)
	for _, r := range []string{"| R37 |", "| R38 |", "| R39 |", "| R40 |", "| R41 |", "| R42 |"} {
		if !strings.Contains(content, r) {
			t.Fatalf("missing load-bearing rule %s in docs/architecture/load-bearing-rules.md", r)
		}
	}

	// Confirm the 11 read-only Knowledge MCP tool names match our default policy YAML.
	policyPath := filepath.Join(root, "internal", "approval", "default_permissions.yaml")
	polData, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read default_permissions.yaml: %v", err)
	}
	pol := string(polData)
	for _, tool := range []string{
		"aegis_kb_list", "aegis_kb_search", "aegis_kb_grep", "aegis_kb_read_document",
		"aegis_kb_read_chunk", "aegis_kb_get_outline", "aegis_kb_list_files",
		"aegis_kb_get_metadata", "aegis_kb_recent", "aegis_kb_tidy_findings", "aegis_kb_health",
	} {
		if !strings.Contains(pol, tool) {
			t.Fatalf("MCP tool %s missing from internal/approval/default_permissions.yaml", tool)
		}
	}

	// Confirm StageOutputInspector is mounted inside both RunDetail and WorkItemsTab (FactoryDetail).
	for _, rel := range []string{
		filepath.Join("admin-console", "src", "screens", "RunDetail.tsx"),
		filepath.Join("admin-console", "src", "components", "factory", "WorkItemsTab.tsx"),
	} {
		b, err := os.ReadFile(filepath.Join(root, rel))
		if err != nil {
			t.Fatalf("read %s: %v", rel, err)
		}
		if !strings.Contains(string(b), "StageOutputInspector") {
			t.Fatalf("%s must mount StageOutputInspector (DF-25)", rel)
		}
	}
}
