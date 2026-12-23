// Package connections implements F21 3-tier integration registry
// (Org -> Workspace -> App/Factory, R33 / F21-D3).
//
// Org connections hold only a secret_ref (vault:/env:/kms:). Secret values are
// resolved through a narrow SecretLookup for the Egress Broker and are NEVER
// present in API DTOs.
package connections

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/redact"
)

var (
	ErrNotFound             = errors.New("connection_not_found")
	ErrForbidden            = errors.New("connection_forbidden")
	ErrInvalidInput         = errors.New("connection_invalid_input")
	ErrPlaintextSecret      = errors.New("connection_plaintext_secret")
	ErrConnectionUnavailable = errors.New("connection_unavailable")
	ErrSecretUnconfigured   = errors.New("connection_secret_unconfigured")
)

const (
	StatusActive  = "active"
	StatusExpired = "expired"
	StatusRevoked = "revoked"
	StatusError   = "error"
)

var validAuthKinds = map[string]bool{
	"oauth2": true, "api_key": true, "webhook_secret": true, "app_install": true,
}

var validStatuses = map[string]bool{
	StatusActive: true, StatusExpired: true, StatusRevoked: true, StatusError: true,
}

// OrgConnection mirrors org_connections (0023). SecretRef is internal only.
type OrgConnection struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Provider    string    `json:"provider"`
	DisplayName string    `json:"display_name"`
	AuthKind    string    `json:"auth_kind"`
	SecretRef   string    `json:"-"`
	Status      string    `json:"status"`
	LastError   string    `json:"last_error,omitempty"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// OrgConnectionDTO is the API projection: no secret value, no secret_ref.
type OrgConnectionDTO struct {
	ID          string    `json:"id"`
	TenantID    string    `json:"tenant_id"`
	Provider    string    `json:"provider"`
	DisplayName string    `json:"display_name"`
	AuthKind    string    `json:"auth_kind"`
	Status      string    `json:"status"`
	HasSecret   bool      `json:"has_secret"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

func (c OrgConnection) DTO() OrgConnectionDTO {
	return OrgConnectionDTO{
		ID: c.ID, TenantID: c.TenantID, Provider: c.Provider,
		DisplayName: c.DisplayName, AuthKind: c.AuthKind, Status: c.Status,
		HasSecret: c.SecretRef != "", CreatedBy: c.CreatedBy,
		CreatedAt: c.CreatedAt, UpdatedAt: c.UpdatedAt,
	}
}

// WorkspaceConnection mirrors workspace_connections (0023).
type WorkspaceConnection struct {
	ID           string    `json:"id"`
	WorkspaceID  string    `json:"workspace_id"`
	ConnectionID string    `json:"connection_id"`
	Alias        string    `json:"alias"`
	Enabled      bool      `json:"enabled"`
	GrantedBy    string    `json:"granted_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// WorkspaceConnectionDTO exposes alias/provider/status only, never secret_ref.
type WorkspaceConnectionDTO struct {
	ID           string    `json:"id"`
	WorkspaceID  string    `json:"workspace_id"`
	ConnectionID string    `json:"connection_id"`
	Alias        string    `json:"alias"`
	Provider     string    `json:"provider"`
	Status       string    `json:"status"`
	Enabled      bool      `json:"enabled"`
	GrantedBy    string    `json:"granted_by"`
	CreatedAt    time.Time `json:"created_at"`
}

// ResolvedConnection is the internal broker view (never serialized to API DTOs).
type ResolvedConnection struct {
	WorkspaceID string
	Alias       string
	Provider    string
	AuthKind    string
	Status      string
	SecretRef   string
	Secret      []byte
}

// SecretLookup resolves a secret_ref to the actual secret for internal callers
// (Egress Broker / webhook signer). Missing secrets fail closed.
type SecretLookup interface {
	Lookup(ctx context.Context, secretRef string) ([]byte, error)
}

// EnvSecretLookup resolves env:<VAR> from the process environment.
type EnvSecretLookup struct{}

func (EnvSecretLookup) Lookup(_ context.Context, ref string) ([]byte, error) {
	if !strings.HasPrefix(ref, "env:") {
		return nil, ErrSecretUnconfigured
	}
	name := strings.TrimPrefix(ref, "env:")
	if name == "" {
		return nil, ErrSecretUnconfigured
	}
	// os.Getenv via indirection to keep the interface leaf-friendly.
	v := lookupEnv(name)
	if v == "" {
		return nil, ErrSecretUnconfigured
	}
	return []byte(v), nil
}

// Store is implemented by MemoryStore and PostgresStore.
type Store interface {
	CreateOrgConnection(ctx context.Context, c OrgConnection) error
	GetOrgConnection(ctx context.Context, id string) (OrgConnection, error)
	ListOrgConnections(ctx context.Context, tenantID string) ([]OrgConnection, error)
	UpdateOrgStatus(ctx context.Context, id, status, lastError string) error

	CreateWorkspaceConnection(ctx context.Context, w WorkspaceConnection) error
	GetWorkspaceConnection(ctx context.Context, workspaceID, alias string) (WorkspaceConnection, error)
	ListWorkspaceConnections(ctx context.Context, workspaceID string) ([]WorkspaceConnection, error)
	SetWorkspaceConnectionEnabled(ctx context.Context, id string, enabled bool) error
}

// SecretRefValid enforces indirection and rejects anything resembling a raw credential.
func SecretRefValid(ref string) bool {
	if !strings.HasPrefix(ref, "vault:") && !strings.HasPrefix(ref, "env:") && !strings.HasPrefix(ref, "kms:") {
		return false
	}
	if len(ref) < 6 || len(ref) > 512 {
		return false
	}
	if redact.Blocked(ref) {
		return false
	}
	return true
}

func validAlias(alias string) bool {
	if len(alias) == 0 || len(alias) > 64 || alias[0] < 'a' || alias[0] > 'z' {
		return false
	}
	for i := 1; i < len(alias); i++ {
		c := alias[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func validateOrgConnection(c OrgConnection) error {
	if c.ID == "" || c.TenantID == "" || c.Provider == "" || c.DisplayName == "" || c.CreatedBy == "" {
		return ErrInvalidInput
	}
	if !validAuthKinds[c.AuthKind] {
		return ErrInvalidInput
	}
	if c.Status == "" {
		c.Status = StatusActive
	}
	if !validStatuses[c.Status] {
		return ErrInvalidInput
	}
	if !SecretRefValid(c.SecretRef) {
		return ErrPlaintextSecret
	}
	return nil
}

// Checker enforces R33 authorization boundaries.
type Checker struct {
	// IsOrgAdmin decides whether principal may administer org_connections for
	// tenantID. Defaults to auth flag "agent.admin.console" or group "org_admin".
	IsOrgAdmin func(ctx context.Context, p auth.Principal, tenantID string) bool
	// TenantForWorkspace resolves a workspace's tenant. If nil, the org
	// connection's TenantID is accepted only when the principal's flags include
	// the tenant-scoped admin grant.
	TenantForWorkspace func(ctx context.Context, workspaceID string) (string, error)
}

// CanCreateOrgConnection allows only org admins to register credentials.
func (c Checker) CanCreateOrgConnection(ctx context.Context, p auth.Principal, tenantID string) error {
	if tenantID == "" || !c.isOrgAdmin(ctx, p, tenantID) {
		return ErrForbidden
	}
	return nil
}

// CanGrant ensures only an org admin may map a connection into a workspace,
// and that the principal is allowed to administer both the credential's tenant
// and the target workspace. A non-admin can never bind a connection to another
// workspace (R33).
func (c Checker) CanGrant(ctx context.Context, p auth.Principal, conn OrgConnection, targetWorkspaceID string) error {
	if targetWorkspaceID == "" || !p.HasWorkspaceAccess(targetWorkspaceID) {
		return ErrForbidden
	}
	if !c.isOrgAdmin(ctx, p, conn.TenantID) {
		return ErrForbidden
	}
	if c.TenantForWorkspace != nil {
		wsTenant, err := c.TenantForWorkspace(ctx, targetWorkspaceID)
		if err != nil || wsTenant != conn.TenantID {
			return ErrForbidden
		}
	}
	return nil
}

// CanUse verifies a workspace may reference an alias (app/factory tier).
func (c Checker) CanUse(p auth.Principal, workspaceID string, w WorkspaceConnection) error {
	if w.WorkspaceID != workspaceID || !p.HasWorkspaceAccess(workspaceID) || !w.Enabled {
		return ErrForbidden
	}
	return nil
}

func (c Checker) isOrgAdmin(ctx context.Context, p auth.Principal, tenantID string) bool {
	if c.IsOrgAdmin != nil {
		return c.IsOrgAdmin(ctx, p, tenantID)
	}
	if tenantID == "" {
		return false
	}
	for _, f := range p.Flags {
		if f == "agent.admin.console" || f == "org.admin" || f == "org.admin:"+tenantID {
			return true
		}
	}
	for _, g := range p.Groups {
		if g == "org_admin" || g == "org_admin:"+tenantID {
			return true
		}
	}
	return false
}
