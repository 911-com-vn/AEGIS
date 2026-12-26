package workitem

import (
	"fmt"
	"strings"
	"sync"
)

// F17-Δ8 #86: Active-branch claim registry prevents two concurrent agents from
// editing or pushing to the same PR branch (adapted from Orca
// `hosted-review-active-branch-claims.ts`).

type BranchClaimRegistry struct {
	mu     sync.Mutex
	claims map[string]string // repo:branch -> ownerRunID
}

func NewBranchClaimRegistry() *BranchClaimRegistry {
	return &BranchClaimRegistry{claims: map[string]string{}}
}

func claimKey(repo, branch string) string {
	return strings.ToLower(strings.TrimSpace(repo)) + ":" + strings.TrimSpace(branch)
}

func (r *BranchClaimRegistry) Claim(repo, branch, runID string) error {
	k := claimKey(repo, branch)
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur, ok := r.claims[k]; ok && cur != runID {
		return fmt.Errorf("branch %s already claimed by %s", branch, cur)
	}
	r.claims[k] = runID
	return nil
}

// ReleaseAll drops every branch the owner holds.
func (r *BranchClaimRegistry) ReleaseAll(owner string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, cur := range r.claims {
		if cur == owner {
			delete(r.claims, k)
		}
	}
}

func (r *BranchClaimRegistry) Release(repo, branch, runID string) {
	k := claimKey(repo, branch)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.claims[k] == runID {
		delete(r.claims, k)
	}
}
