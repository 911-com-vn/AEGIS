package identity

import (
	"context"
	"slices"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

// DelegationLister is the part of capability.TokenStore the chain is read from.
type DelegationLister interface {
	ListBySubject(ctx context.Context, subjectID string) ([]capability.TokenRecord, error)
}

// AuthorityChain returns the principals behind id in a workspace (N5): everyone
// on a live delegation to it, from the human who issued it, then id itself. A
// principal nobody delegated to stands alone.
//
// Several live delegations are merged. That is deliberate for A8, which bars
// the people who gave an agent its authority from approving its requests: any
// one of the delegations may be the one it is acting under.
func AuthorityChain(ctx context.Context, tokens DelegationLister, id, workspaceID string, now time.Time) ([]string, error) {
	if id == "" {
		return nil, nil
	}
	recs, err := tokens.ListBySubject(ctx, id)
	if err != nil {
		return []string{id}, err
	}
	var chain []string
	for _, r := range recs {
		if r.Revoked || !r.ExpiresAt.After(now) || (workspaceID != "" && r.WorkspaceID != workspaceID) {
			continue
		}
		for _, p := range r.AuthorityChain {
			if p != "" && p != id && !slices.Contains(chain, p) {
				chain = append(chain, p)
			}
		}
	}
	return append(chain, id), nil
}
