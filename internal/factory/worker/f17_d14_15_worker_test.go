package worker

import "testing"

func TestProviderInternalsAndTemplateValidator(t *testing.T) {
	c := ContextCategories{System: 100, Tools: 50, Messages: 200}
	if c.Total() != 350 {
		t.Fatalf("got %d", c.Total())
	}
	if lost := DetectLostSkills([]string{"review", "lint"}, []string{"review"}); len(lost) != 1 || lost[0] != "lint" {
		t.Fatalf("unexpected lost: %v", lost)
	}
	if !IsCodexSandboxDenial("error: Read-only file system") {
		t.Fatal("expected sandbox denial match")
	}
	if err := ValidateCustomProviderSpec(CustomProviderSpec{ID: "", Engine: "acp"}); err == nil {
		t.Fatal("expected validation error")
	}
}
