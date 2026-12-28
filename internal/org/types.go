// Package org implements Paperclip-inspired Organization Management for AEGIS:
// Workspace Memberships (Wave Org-1), Teams/Departments, Org Hierarchy &
// Reporting Tree, and Invite/Join-Request Onboarding.
package org

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"time"
)

const (
	RoleOwner    = "owner"
	RoleAdmin    = "admin"
	RoleOperator = "operator"
	RoleViewer   = "viewer"

	StatusPending   = "pending"
	StatusActive    = "active"
	StatusSuspended = "suspended"

	TeamRoleLead   = "lead"
	TeamRoleMember = "member"

	VisibilityWorkspaceOpen = "workspace_open"
	VisibilityTeamPrivate   = "team_private"
)

var (
	ErrNotFound          = errors.New("org: not found")
	ErrInvalidInput      = errors.New("org: invalid input")
	ErrDuplicateSlug     = errors.New("org: team slug already exists in workspace")
	ErrLastOwnerRequired = errors.New("org: cannot remove or demote the last active workspace owner")

	reSlug = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{1,63}$`)
)

// WorkspaceMembership represents a human or agent principal's role inside one workspace.
type WorkspaceMembership struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspace_id"`
	PrincipalKind string    `json:"principal_kind"` // human | agent
	PrincipalID   string    `json:"principal_id"`
	Role          string    `json:"role"`   // owner | admin | operator | viewer
	Status        string    `json:"status"` // pending | active | suspended
	AddedBy       string    `json:"added_by,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
}

// Team represents an organizational unit / department inside a workspace.
type Team struct {
	ID                        string     `json:"id"`
	WorkspaceID               string     `json:"workspace_id"`
	Slug                      string     `json:"slug"`
	Name                      string     `json:"name"`
	Description               string     `json:"description,omitempty"`
	DeptID                    string     `json:"dept_id,omitempty"`
	DefaultResourceVisibility string     `json:"default_resource_visibility"` // workspace_open | team_private
	CreatedBy                 string     `json:"created_by,omitempty"`
	ArchivedAt                *time.Time `json:"archived_at,omitempty"`
	CreatedAt                 time.Time  `json:"created_at"`
	UpdatedAt                 time.Time  `json:"updated_at"`
}

// TeamMember links a human or agent principal to a Team as lead or member.
type TeamMember struct {
	ID            string    `json:"id"`
	WorkspaceID   string    `json:"workspace_id"`
	TeamID        string    `json:"team_id"`
	PrincipalKind string    `json:"principal_kind"` // human | agent
	PrincipalID   string    `json:"principal_id"`
	Role          string    `json:"role"` // lead | member
	AddedBy       string    `json:"added_by,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func ValidWorkspaceRole(role string) bool {
	switch strings.TrimSpace(role) {
	case RoleOwner, RoleAdmin, RoleOperator, RoleViewer:
		return true
	default:
		return false
	}
}

func ValidMembershipStatus(st string) bool {
	switch strings.TrimSpace(st) {
	case StatusPending, StatusActive, StatusSuspended:
		return true
	default:
		return false
	}
}

func ValidPrincipalKind(kind string) bool {
	k := strings.TrimSpace(kind)
	return k == "human" || k == "agent"
}

func ValidTeamRole(role string) bool {
	r := strings.TrimSpace(role)
	return r == TeamRoleLead || r == TeamRoleMember
}

func ValidTeamVisibility(v string) bool {
	s := strings.TrimSpace(v)
	return s == VisibilityWorkspaceOpen || s == VisibilityTeamPrivate
}

func NormalizeSlug(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.ReplaceAll(s, " ", "-")
	return s
}

func ValidSlug(s string) bool {
	return reSlug.MatchString(s)
}
