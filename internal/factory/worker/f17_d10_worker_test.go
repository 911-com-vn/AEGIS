package worker

import (
	"testing"
	"time"
)

func TestSkillLearnerImportAndGitHubPin(t *testing.T) {
	d := ProposeSkillDraft("sk", "run_1", "fix lint", time.Time{})
	if d.Status != "draft" {
		t.Fatalf("must start as draft, got %q", d.Status)
	}
	if err := ValidateImportSourcePath("../etc/passwd"); err == nil {
		t.Fatal("traversal must fail")
	}
	if err := ValidateGitHubSkillPin("org/repo", "main"); err == nil {
		t.Fatal("branch ref must fail; require 40-hex SHA")
	}
	if err := ValidateGitHubSkillPin("org/repo", "0123456789abcdef0123456789abcdef01234567"); err != nil {
		t.Fatalf("valid SHA rejected: %v", err)
	}
}
