package integration

import "testing"

func TestDetectForgeProvider(t *testing.T) {
	if got := DetectForgeProvider("https://github.com/org/repo.git"); got != "github" {
		t.Fatalf("got %q", got)
	}
	if got := DetectForgeProvider("https://dev.azure.com/org/proj"); got != "azure_devops" {
		t.Fatalf("got %q", got)
	}
}
