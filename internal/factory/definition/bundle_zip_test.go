package definition

import (
	"strings"
	"testing"
)

func TestBundleZip_ExportScrubsSecretsAndRoundTrips(t *testing.T) {
	raw := map[string]string{
		"factory.yaml":             "name: demo\ntoken: ghp_1234567890abcdefghij12345\n",
		"workers/review/worker.md": "Always review carefully. Never use sk-ant-secretkey1234567890",
	}
	archive, scrubbed, err := ExportBundleZip(raw)
	if err != nil {
		t.Fatalf("ExportBundleZip: %v", err)
	}
	if scrubbed != 2 {
		t.Fatalf("expected 2 secrets scrubbed, got %d", scrubbed)
	}
	files, alias, err := ImportBundleZip(archive, "demo", "rename")
	if err != nil {
		t.Fatalf("ImportBundleZip: %v", err)
	}
	if alias != "demo-imported" {
		t.Fatalf("expected renamed alias, got %s", alias)
	}
	if strings.Contains(files["factory.yaml"], "ghp_") || !strings.Contains(files["factory.yaml"], "${AEGIS_REDACTED_SECRET}") {
		t.Fatalf("secret was not scrubbed: %s", files["factory.yaml"])
	}
}
