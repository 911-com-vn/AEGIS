// Package serviceaccount keeps the principals that machines act as (AG-21):
// accounts, their tokens, and which unattended work runs as which account.
//
// Nothing is cached: a revocation holds for the next request and the next
// dispatch on every gateway that shares the database.
package serviceaccount

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
)

const (
	IDPrefix = "svc_"

	StateActive   = "active"
	StateDisabled = "disabled"
	StateRevoked  = "revoked"

	TargetFactory    = "factory"
	TargetAutomation = "automation"

	DefaultTokenDays = 90
	MaxTokenDays     = 365
	maxLiveTokens    = 20
)

var (
	ErrNotFound = errors.New("service_account_not_found")
	ErrRevoked  = errors.New("service_account_revoked")
	ErrConflict = errors.New("service_account_name_taken")
	// ErrForbidden marks rights that the caller may not hand out.
	ErrForbidden = errors.New("service_account_forbidden")
	ErrInvalid   = errors.New("service_account_invalid")
)

// IsID reports whether a principal ID is that of a service account.
func IsID(id string) bool { return strings.HasPrefix(id, IDPrefix) }

type Account struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	Name        string     `json:"name"`
	Scopes      []string   `json:"scopes"`
	FactoryID   string     `json:"factory_id,omitempty"`
	State       string     `json:"state"`
	ExpiresAt   *time.Time `json:"expires_at,omitempty"`
	// SpendLimitUSD is the limit per spend period of the workspace; nil leaves the
	// account to the default of the workspace.
	SpendLimitUSD *float64     `json:"spend_limit_usd"`
	SpentUSD      float64      `json:"spent_usd"`
	CreatedBy     string       `json:"created_by"`
	CreatedAt     time.Time    `json:"created_at"`
	LastUsedAt    *time.Time   `json:"last_used_at,omitempty"`
	Blocked       string       `json:"blocked,omitempty"` // why it cannot act now
	Tokens        []Token      `json:"tokens"`
	Assignments   []Assignment `json:"assignments"`
}

type Token struct {
	ID         string     `json:"id"`
	AccountID  string     `json:"account_id"`
	Name       string     `json:"name"`
	Prefix     string     `json:"prefix"`
	CreatedBy  string     `json:"created_by"`
	CreatedAt  time.Time  `json:"created_at"`
	ExpiresAt  time.Time  `json:"expires_at"`
	LastUsedAt *time.Time `json:"last_used_at,omitempty"`
	RevokedAt  *time.Time `json:"revoked_at,omitempty"`
}

// IssuedToken carries the secret, which exists only in this answer.
type IssuedToken struct {
	Token
	Secret string `json:"token"`
}

// Assignment says that the unattended work of a target runs as an account.
type Assignment struct {
	TargetKind string `json:"target_kind"`
	TargetID   string `json:"target_id"`
	AccountID  string `json:"account_id"`
}

type TokenRequest struct {
	Name          string `json:"name"`
	ExpiresInDays int    `json:"expires_in_days"` // 0 = DefaultTokenDays
}

func (r TokenRequest) lifetime() (time.Duration, error) {
	days := r.ExpiresInDays
	if days == 0 {
		days = DefaultTokenDays
	}
	if days < 0 || days > MaxTokenDays {
		return 0, fmt.Errorf("%w: a token lasts 1 to %d days", ErrInvalid, MaxTokenDays)
	}
	if len(r.Name) > 80 {
		return 0, fmt.Errorf("%w: the token name is too long", ErrInvalid)
	}
	return time.Duration(days) * 24 * time.Hour, nil
}

type CreateRequest struct {
	WorkspaceID   string     `json:"workspace_id"`
	Name          string     `json:"name"`
	Scopes        []string   `json:"scopes"`
	FactoryID     string     `json:"factory_id"`
	ExpiresAt     *time.Time `json:"expires_at"`
	SpendLimitUSD *float64   `json:"spend_limit_usd"`
	// Token, when set, is made with the account, or neither is.
	Token *TokenRequest `json:"token"`
}

type UpdateRequest struct {
	State         string     `json:"state"`
	Scopes        []string   `json:"scopes"`
	ExpiresAt     *time.Time `json:"expires_at"`
	NoExpiry      bool       `json:"no_expiry"`
	SpendLimitUSD *float64   `json:"spend_limit_usd"`
	NoSpendLimit  bool       `json:"no_spend_limit"`
}

// CheckManager says whether p may manage the accounts of a workspace. Only
// people may: an account can never make another one, or a token.
func CheckManager(p auth.Principal, workspaceID string) error {
	if p.ID == "" || p.Kind != auth.KindHuman || p.ServiceAccountID != "" {
		return fmt.Errorf("%w: only a person can manage service accounts", ErrForbidden)
	}
	if workspaceID == "" || !p.HasWorkspaceAccess(workspaceID) && !authz.HasAdminFlag(p) {
		return fmt.Errorf("%w: no access to workspace %q", ErrForbidden, workspaceID)
	}
	return nil
}

// checkScopes returns the scopes sorted, if creator holds each of them and a
// service account may have it.
func checkScopes(creator auth.Principal, scopes []string, factoryID string) ([]string, error) {
	out := []string{}
	for _, s := range scopes {
		s = strings.TrimSpace(s)
		if !slices.Contains(authz.ServiceAccountScopes, s) {
			return nil, fmt.Errorf("%w: a service account cannot have scope %q", ErrForbidden, s)
		}
		if !authz.HasScope(creator, s) {
			return nil, fmt.Errorf("%w: you do not have scope %q yourself", ErrForbidden, s)
		}
		// Runs and tables belong to the workspace, not to a factory.
		if factoryID != "" && (strings.HasPrefix(s, "run.") || strings.HasPrefix(s, "data.")) {
			return nil, fmt.Errorf("%w: scope %q does not fit an account of one factory", ErrInvalid, s)
		}
		out = append(out, s)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func blocked(state string, expiresAt *time.Time, suspended bool, now time.Time) string {
	switch {
	case state == StateRevoked:
		return "service_account_revoked"
	case state != StateActive:
		return "service_account_disabled"
	case expiresAt != nil && !expiresAt.After(now):
		return "service_account_expired"
	case suspended:
		return "service_account_suspended"
	}
	return ""
}
