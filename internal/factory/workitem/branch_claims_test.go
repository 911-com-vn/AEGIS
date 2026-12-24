package workitem

import "testing"

func TestBranchClaimRegistry(t *testing.T) {
	r := NewBranchClaimRegistry()
	if err := r.Claim("org/repo", "feat/x", "run_1"); err != nil {
		t.Fatalf("claim1: %v", err)
	}
	if err := r.Claim("org/repo", "feat/x", "run_2"); err == nil {
		t.Fatal("expected conflict for second run")
	}
	r.Release("org/repo", "feat/x", "run_1")
	if err := r.Claim("org/repo", "feat/x", "run_2"); err != nil {
		t.Fatalf("claim after release: %v", err)
	}
}
