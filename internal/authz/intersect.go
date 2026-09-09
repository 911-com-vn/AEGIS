package authz

import (
	"context"
	"errors"
	"fmt"
	"sort"
)

// ErrFlagMismatch is returned when a derived capability token's flags
// fall entirely off the principal (D0 violation). Callers MUST surface
// this as 403 Forbidden. Note the asymmetry: if the token claims
// [A,B] but the principal only has [A], the token is still valid — only
// the B-grant is dropped. The function returns the surviving flags.
// We only error when ALL claimed flags are gone.
var ErrFlagMismatch = errors.New("authz: token flags not all present on principal")

// ErrRoleTagMissing is returned when a token lacks a required role or
// tag for the requested resource (F12 D3). Callers MUST surface this as
// 403 Forbidden.
var ErrRoleTagMissing = errors.New("authz: token lacks required role/tag")

// RequireRoleTag returns nil if the token's roles and tags include every
// required role and tag for the requested resource. An empty required
// list always passes. This is the F12 D3 role/tag scoping check.
func RequireRoleTag(roles, tags, requiredRoles, requiredTags []string) error {
	roleSet := make(map[string]struct{}, len(roles))
	for _, r := range roles {
		roleSet[r] = struct{}{}
	}
	for _, rr := range requiredRoles {
		if _, ok := roleSet[rr]; !ok {
			return fmt.Errorf("%w: role %q", ErrRoleTagMissing, rr)
		}
	}
	tagSet := make(map[string]struct{}, len(tags))
	for _, t := range tags {
		tagSet[t] = struct{}{}
	}
	for _, rt := range requiredTags {
		if _, ok := tagSet[rt]; !ok {
			return fmt.Errorf("%w: tag %q", ErrRoleTagMissing, rt)
		}
	}
	return nil
}

// IdentityProvider is the minimal surface F6 needs from F3.
type IdentityProvider interface {
	GetPrincipalFlags(ctx context.Context, principalID string) ([]string, error)
}

// Intersect returns the subset of `claimed` that are still set on the
// principal per the F3 IDP. Returns ErrFlagMismatch if NO claimed flags
// remain (the token has no surviving authority).
//
// The returned slice is sorted for stable test assertions; production
// callers MUST NOT assume any particular ordering.
func Intersect(ctx context.Context, idp IdentityProvider, principalID string, claimed []string) ([]string, error) {
	if idp == nil {
		return nil, fmt.Errorf("authz: nil IDP")
	}
	if len(claimed) == 0 {
		return nil, nil
	}
	current, err := idp.GetPrincipalFlags(ctx, principalID)
	if err != nil {
		return nil, fmt.Errorf("authz: lookup: %w", err)
	}
	set := make(map[string]struct{}, len(current))
	for _, f := range current {
		set[f] = struct{}{}
	}
	out := make([]string, 0, len(claimed))
	for _, c := range claimed {
		if _, ok := set[c]; ok {
			out = append(out, c)
		}
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, ErrFlagMismatch
	}
	return out, nil
}
