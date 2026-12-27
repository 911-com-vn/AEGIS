package metrics

import (
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

func TestParseDefinitionFilesHandlesJSONBArrayAndWrapper(t *testing.T) {
	// 0016_factories.sql stores files as a JSONB array: [{"path":...,"content":...}]
	rawArray := []byte(`[{"path":"factory.yaml","content":"schemaVersion: \"0.2.0\"\nname: demo\nrepositories:\n  - owner: acme\n    name: widget\nx-aegis:\n  metrics:\n    platformHourlyRateUSD: 42\n    agentLogins:\n      - aegis-bot\n"}]`)
	files := parseDefinitionFiles(rawArray)
	if len(files) != 1 || files[0].Path != "factory.yaml" {
		t.Fatalf("array parse got %+v, want 1 file", files)
	}
	tree, errs := definition.Parse(files)
	if tree == nil || len(errs) > 0 {
		t.Fatalf("definition.Parse failed: %v", errs)
	}
	if len(tree.Factory.Repositories) != 1 || tree.Factory.Repositories[0].Owner != "acme" {
		t.Fatalf("repos = %+v, want acme/widget", tree.Factory.Repositories)
	}

	// Legacy wrapper {"files":[...]} still parses.
	rawWrap := []byte(`{"files":[{"path":"factory.yaml","content":"apiVersion: v1"}]}`)
	if got := parseDefinitionFiles(rawWrap); len(got) != 1 || got[0].Path != "factory.yaml" {
		t.Fatalf("wrapper parse got %+v, want 1 file", got)
	}
}
