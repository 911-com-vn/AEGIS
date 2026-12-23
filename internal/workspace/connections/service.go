package connections

import (
	"context"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/workspace"
)

// Service coordinates org-credential registration, workspace grants and
// internal alias resolution. It never serializes secret material.
type Service struct {
	Store  Store
	Check  Checker
	Secret SecretLookup // optional; nil fails closed on Resolve
	Now    func() time.Time
}

func (s *Service) clock() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

type CreateOrgInput struct {
	TenantID    string
	Provider    string
	DisplayName string
	AuthKind    string
	SecretRef   string
	CreatedBy   string
}

// CreateOrgConnection registers a credential by reference (org-admin only).
func (s *Service) CreateOrgConnection(ctx context.Context, p auth.Principal, in CreateOrgInput) (OrgConnectionDTO, error) {
	if err := s.Check.CanCreateOrgConnection(ctx, p, in.TenantID); err != nil {
		return OrgConnectionDTO{}, err
	}
	c := OrgConnection{
		ID: "", TenantID: in.TenantID, Provider: in.Provider,
		DisplayName: in.DisplayName, AuthKind: in.AuthKind, SecretRef: in.SecretRef,
		Status: StatusActive, CreatedBy: in.CreatedBy,
		CreatedAt: s.clock(), UpdatedAt: s.clock(),
	}
	id, err := workspace.NewID("conn_")
	if err != nil {
		return OrgConnectionDTO{}, err
	}
	c.ID = id
	if err := validateOrgConnection(c); err != nil {
		return OrgConnectionDTO{}, err
	}
	if err := s.Store.CreateOrgConnection(ctx, c); err != nil {
		return OrgConnectionDTO{}, err
	}
	return c.DTO(), nil
}

// ListOrgConnections returns DTOs (no secret_ref, no secret value).
func (s *Service) ListOrgConnections(ctx context.Context, p auth.Principal, tenantID string) ([]OrgConnectionDTO, error) {
	if !s.Check.isOrgAdmin(ctx, p, tenantID) {
		return nil, ErrForbidden
	}
	orgs, err := s.Store.ListOrgConnections(ctx, tenantID)
	if err != nil {
		return nil, err
	}
	out := make([]OrgConnectionDTO, 0, len(orgs))
	for _, c := range orgs {
		out = append(out, c.DTO())
	}
	return out, nil
}

type BindInput struct {
	WorkspaceID  string
	ConnectionID string
	Alias        string
}

// BindWorkspaceConnection grants an org connection to a workspace.
// Non-admin principals cannot bind a connection to any workspace (R33).
func (s *Service) BindWorkspaceConnection(ctx context.Context, p auth.Principal, in BindInput) (WorkspaceConnectionDTO, error) {
	if !validAlias(in.Alias) || in.WorkspaceID == "" || in.ConnectionID == "" {
		return WorkspaceConnectionDTO{}, ErrInvalidInput
	}
	conn, err := s.Store.GetOrgConnection(ctx, in.ConnectionID)
	if err != nil {
		return WorkspaceConnectionDTO{}, err
	}
	if err := s.Check.CanGrant(ctx, p, conn, in.WorkspaceID); err != nil {
		return WorkspaceConnectionDTO{}, err
	}
	if conn.Status != StatusActive {
		return WorkspaceConnectionDTO{}, ErrConnectionUnavailable
	}
	id, err := workspace.NewID("wconn_")
	if err != nil {
		return WorkspaceConnectionDTO{}, err
	}
	w := WorkspaceConnection{
		ID: id, WorkspaceID: in.WorkspaceID, ConnectionID: conn.ID,
		Alias: in.Alias, Enabled: true, GrantedBy: p.ID, CreatedAt: s.clock(),
	}
	if err := s.Store.CreateWorkspaceConnection(ctx, w); err != nil {
		return WorkspaceConnectionDTO{}, err
	}
	return WorkspaceConnectionDTO{
		ID: w.ID, WorkspaceID: w.WorkspaceID, ConnectionID: w.ConnectionID,
		Alias: w.Alias, Provider: conn.Provider, Status: conn.Status,
		Enabled: w.Enabled, GrantedBy: w.GrantedBy, CreatedAt: w.CreatedAt,
	}, nil
}

// ListWorkspaceConnections returns DTOs scoped to workspaceID; cross-workspace
// access returns an empty list rather than leaking anything.
func (s *Service) ListWorkspaceConnections(ctx context.Context, p auth.Principal, workspaceID string) ([]WorkspaceConnectionDTO, error) {
	if !p.HasWorkspaceAccess(workspaceID) {
		return nil, ErrForbidden
	}
	rows, err := s.Store.ListWorkspaceConnections(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	out := make([]WorkspaceConnectionDTO, 0, len(rows))
	for _, w := range rows {
		conn, err := s.Store.GetOrgConnection(ctx, w.ConnectionID)
		if err != nil {
			continue
		}
		out = append(out, WorkspaceConnectionDTO{
			ID: w.ID, WorkspaceID: w.WorkspaceID, ConnectionID: w.ConnectionID,
			Alias: w.Alias, Provider: conn.Provider, Status: conn.Status,
			Enabled: w.Enabled, GrantedBy: w.GrantedBy, CreatedAt: w.CreatedAt,
		})
	}
	return out, nil
}

// Resolve returns the internal broker view for a workspace alias. Secret is
// populated only when SecretLookup is configured; missing secrets fail closed.
// Callers MUST NOT serialize the returned struct to API responses.
func (s *Service) Resolve(ctx context.Context, p auth.Principal, workspaceID, alias string) (ResolvedConnection, error) {
	w, err := s.Store.GetWorkspaceConnection(ctx, workspaceID, alias)
	if err != nil {
		return ResolvedConnection{}, ErrNotFound
	}
	if err := s.Check.CanUse(p, workspaceID, w); err != nil {
		return ResolvedConnection{}, err
	}
	conn, err := s.Store.GetOrgConnection(ctx, w.ConnectionID)
	if err != nil {
		return ResolvedConnection{}, ErrNotFound
	}
	if conn.Status != StatusActive {
		return ResolvedConnection{}, ErrConnectionUnavailable
	}
	rc := ResolvedConnection{
		WorkspaceID: workspaceID, Alias: alias, Provider: conn.Provider,
		AuthKind: conn.AuthKind, Status: conn.Status, SecretRef: conn.SecretRef,
	}
	if s.Secret != nil {
		val, err := s.Secret.Lookup(ctx, conn.SecretRef)
		if err != nil || len(val) == 0 {
			return ResolvedConnection{}, ErrSecretUnconfigured
		}
		rc.Secret = val
	}
	return rc, nil
}

// SetStatus lets an org admin revoke/expire a connection; F19 may hook this
// to emit paused_connection.
func (s *Service) SetStatus(ctx context.Context, p auth.Principal, id, status, lastError string) error {
	if !validStatuses[status] {
		return ErrInvalidInput
	}
	conn, err := s.Store.GetOrgConnection(ctx, id)
	if err != nil {
		return err
	}
	if !s.Check.isOrgAdmin(ctx, p, conn.TenantID) {
		return ErrForbidden
	}
	return s.Store.UpdateOrgStatus(ctx, id, status, lastError)
}
