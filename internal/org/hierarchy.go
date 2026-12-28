package org

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	ErrOrgCycle         = errors.New("org: reporting hierarchy cycle detected")
	ErrInviteInvalid    = errors.New("org: invite not found, revoked, expired, or already used")
	ErrJoinAlreadyFinal = errors.New("org: join request already reviewed")
)

type ReportingEdge struct {
	WorkspaceID   string    `json:"workspace_id"`
	SubordinateID string    `json:"subordinate_id"`
	ManagerID     string    `json:"manager_id"`
	UpdatedBy     string    `json:"updated_by,omitempty"`
	UpdatedAt     time.Time `json:"updated_at"`
}

type OrgChart struct {
	WorkspaceID    string              `json:"workspace_id"`
	Edges          []ReportingEdge     `json:"edges"`
	Roots          []string            `json:"roots"`
	ChainOfCommand map[string][]string `json:"chain_of_command"`
}

type WorkspaceInvite struct {
	ID               string     `json:"id"`
	WorkspaceID      string     `json:"workspace_id"`
	AllowedJoinTypes string     `json:"allowed_join_types"` // human | agent | both
	DefaultRole      string     `json:"default_role"`       // owner | admin | operator | viewer
	DefaultGrants    []string   `json:"default_grants"`
	ExpiresAt        time.Time  `json:"expires_at"`
	InvitedBy        string     `json:"invited_by,omitempty"`
	RevokedAt        *time.Time `json:"revoked_at,omitempty"`
	AcceptedAt       *time.Time `json:"accepted_at,omitempty"`
	CreatedAt        time.Time  `json:"created_at"`
}

type JoinRequest struct {
	ID            string     `json:"id"`
	InviteID      string     `json:"invite_id"`
	WorkspaceID   string     `json:"workspace_id"`
	RequestType   string     `json:"request_type"` // human | agent
	Status        string     `json:"status"`       // pending_approval | approved | rejected
	PrincipalID   string     `json:"principal_id,omitempty"`
	EmailSnapshot string     `json:"email_snapshot,omitempty"`
	AgentName     string     `json:"agent_name,omitempty"`
	Capabilities  string     `json:"capabilities,omitempty"`
	ReviewedBy    string     `json:"reviewed_by,omitempty"`
	ReviewedAt    *time.Time `json:"reviewed_at,omitempty"`
	CreatedAt     time.Time  `json:"created_at"`
}

type AcceptInviteInput struct {
	RequestType   string
	PrincipalID   string
	EmailSnapshot string
	AgentName     string
	Capabilities  string
}

type HierarchyInviteStore interface {
	GetOrgChart(ctx context.Context, workspaceID string) (OrgChart, error)
	SetManager(ctx context.Context, workspaceID, subordinateID, managerID, actorID string) (ReportingEdge, error)
	RemoveManager(ctx context.Context, workspaceID, subordinateID string) error

	CreateInvite(ctx context.Context, inv WorkspaceInvite) (WorkspaceInvite, string, error)
	ListInvites(ctx context.Context, workspaceID string) ([]WorkspaceInvite, error)
	RevokeInvite(ctx context.Context, workspaceID, inviteID string) error
	AcceptInvite(ctx context.Context, rawToken string, in AcceptInviteInput) (JoinRequest, WorkspaceInvite, error)

	ListJoinRequests(ctx context.Context, workspaceID, status string) ([]JoinRequest, error)
	ReviewJoinRequest(ctx context.Context, workspaceID, reqID string, approve bool, reviewerID string) (JoinRequest, string, error)
}

func randomSecret(bytesLen int) string {
	b := make([]byte, bytesLen)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}

func hashToken(raw string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(raw)))
	return hex.EncodeToString(sum[:])
}

func buildOrgChart(ws string, edges []ReportingEdge) OrgChart {
	if edges == nil {
		edges = []ReportingEdge{}
	}
	parent := make(map[string]string, len(edges))
	nodes := make(map[string]struct{}, len(edges)*2)
	for _, e := range edges {
		parent[e.SubordinateID] = e.ManagerID
		nodes[e.SubordinateID] = struct{}{}
		nodes[e.ManagerID] = struct{}{}
	}
	roots := make([]string, 0)
	chains := make(map[string][]string, len(nodes))
	for n := range nodes {
		if _, hasParent := parent[n]; !hasParent {
			roots = append(roots, n)
		}
		chain := make([]string, 0)
		seen := map[string]struct{}{n: {}}
		cur := n
		for {
			mgr, ok := parent[cur]
			if !ok {
				break
			}
			if _, loop := seen[mgr]; loop {
				break
			}
			seen[mgr] = struct{}{}
			chain = append(chain, mgr)
			cur = mgr
		}
		chains[n] = chain
	}
	sort.Strings(roots)
	sort.Slice(edges, func(i, j int) bool { return edges[i].SubordinateID < edges[j].SubordinateID })
	return OrgChart{
		WorkspaceID:    ws,
		Edges:          edges,
		Roots:          roots,
		ChainOfCommand: chains,
	}
}

func wouldCreateCycle(parent map[string]string, sub, mgr string) bool {
	if sub == mgr {
		return true
	}
	cur := mgr
	seen := map[string]struct{}{sub: {}}
	for {
		if _, loop := seen[cur]; loop {
			return true
		}
		seen[cur] = struct{}{}
		next, ok := parent[cur]
		if !ok {
			return false
		}
		cur = next
	}
}

// MemoryHierarchyStore is the standalone/in-memory implementation of Wave Org-3.
type MemoryHierarchyStore struct {
	mu           sync.RWMutex
	edges        map[string]ReportingEdge   // ws|sub -> edge
	invites      map[string]WorkspaceInvite // id -> invite
	inviteByHash map[string]string          // hash -> id
	joinReqs     map[string]JoinRequest     // id -> req
}

func NewMemoryHierarchyStore() *MemoryHierarchyStore {
	return &MemoryHierarchyStore{
		edges:        map[string]ReportingEdge{},
		invites:      map[string]WorkspaceInvite{},
		inviteByHash: map[string]string{},
		joinReqs:     map[string]JoinRequest{},
	}
}

func (s *MemoryHierarchyStore) GetOrgChart(_ context.Context, workspaceID string) (OrgChart, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	edges := make([]ReportingEdge, 0)
	for _, e := range s.edges {
		if e.WorkspaceID == workspaceID {
			edges = append(edges, e)
		}
	}
	return buildOrgChart(workspaceID, edges), nil
}

func (s *MemoryHierarchyStore) SetManager(_ context.Context, workspaceID, subordinateID, managerID, actorID string) (ReportingEdge, error) {
	sub := strings.TrimSpace(subordinateID)
	mgr := strings.TrimSpace(managerID)
	if workspaceID == "" || sub == "" || mgr == "" {
		return ReportingEdge{}, fmt.Errorf("%w: subordinate_id and manager_id required", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	parent := map[string]string{}
	for _, e := range s.edges {
		if e.WorkspaceID == workspaceID {
			parent[e.SubordinateID] = e.ManagerID
		}
	}
	if wouldCreateCycle(parent, sub, mgr) {
		return ReportingEdge{}, ErrOrgCycle
	}
	edge := ReportingEdge{
		WorkspaceID:   workspaceID,
		SubordinateID: sub,
		ManagerID:     mgr,
		UpdatedBy:     actorID,
		UpdatedAt:     time.Now().UTC(),
	}
	s.edges[workspaceID+"|"+sub] = edge
	return edge, nil
}

func (s *MemoryHierarchyStore) RemoveManager(_ context.Context, workspaceID, subordinateID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := workspaceID + "|" + strings.TrimSpace(subordinateID)
	if _, ok := s.edges[key]; !ok {
		return ErrNotFound
	}
	delete(s.edges, key)
	return nil
}

func (s *MemoryHierarchyStore) CreateInvite(_ context.Context, inv WorkspaceInvite) (WorkspaceInvite, string, error) {
	if inv.WorkspaceID == "" {
		return WorkspaceInvite{}, "", fmt.Errorf("%w: workspace_id required", ErrInvalidInput)
	}
	if inv.AllowedJoinTypes == "" {
		inv.AllowedJoinTypes = "both"
	}
	if inv.DefaultRole == "" {
		inv.DefaultRole = RoleOperator
	}
	if !ValidWorkspaceRole(inv.DefaultRole) {
		return WorkspaceInvite{}, "", fmt.Errorf("%w: invalid default_role", ErrInvalidInput)
	}
	if inv.DefaultGrants == nil {
		inv.DefaultGrants = []string{}
	}
	if inv.ExpiresAt.IsZero() {
		inv.ExpiresAt = time.Now().UTC().Add(72 * time.Hour)
	}
	if inv.ID == "" {
		inv.ID = newID("inv")
	}
	inv.CreatedAt = time.Now().UTC()
	raw := "aegis_inv_" + randomSecret(24)
	h := hashToken(raw)

	s.mu.Lock()
	defer s.mu.Unlock()
	s.invites[inv.ID] = inv
	s.inviteByHash[h] = inv.ID
	return inv, raw, nil
}

func (s *MemoryHierarchyStore) ListInvites(_ context.Context, workspaceID string) ([]WorkspaceInvite, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]WorkspaceInvite, 0)
	for _, inv := range s.invites {
		if inv.WorkspaceID == workspaceID {
			out = append(out, inv)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryHierarchyStore) RevokeInvite(_ context.Context, workspaceID, inviteID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invites[inviteID]
	if !ok || inv.WorkspaceID != workspaceID {
		return ErrNotFound
	}
	now := time.Now().UTC()
	inv.RevokedAt = &now
	s.invites[inviteID] = inv
	return nil
}

func (s *MemoryHierarchyStore) AcceptInvite(_ context.Context, rawToken string, in AcceptInviteInput) (JoinRequest, WorkspaceInvite, error) {
	h := hashToken(rawToken)
	s.mu.Lock()
	defer s.mu.Unlock()
	invID, ok := s.inviteByHash[h]
	if !ok {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	inv := s.invites[invID]
	now := time.Now().UTC()
	if inv.RevokedAt != nil || inv.AcceptedAt != nil || now.After(inv.ExpiresAt) {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	reqType := strings.TrimSpace(in.RequestType)
	if reqType == "" {
		reqType = "human"
	}
	if reqType != "human" && reqType != "agent" {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	if inv.AllowedJoinTypes != "both" && inv.AllowedJoinTypes != reqType {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	inv.AcceptedAt = &now
	s.invites[invID] = inv

	status := "pending_approval"
	var reviewedAt *time.Time
	if reqType == "human" {
		status = "approved"
		reviewedAt = &now
	}
	jr := JoinRequest{
		ID:            newID("jreq"),
		InviteID:      inv.ID,
		WorkspaceID:   inv.WorkspaceID,
		RequestType:   reqType,
		Status:        status,
		PrincipalID:   strings.TrimSpace(in.PrincipalID),
		EmailSnapshot: strings.TrimSpace(in.EmailSnapshot),
		AgentName:     strings.TrimSpace(in.AgentName),
		Capabilities:  strings.TrimSpace(in.Capabilities),
		ReviewedAt:    reviewedAt,
		CreatedAt:     now,
	}
	s.joinReqs[jr.ID] = jr
	return jr, inv, nil
}

func (s *MemoryHierarchyStore) ListJoinRequests(_ context.Context, workspaceID, status string) ([]JoinRequest, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]JoinRequest, 0)
	for _, jr := range s.joinReqs {
		if jr.WorkspaceID != workspaceID {
			continue
		}
		if status != "" && jr.Status != status {
			continue
		}
		out = append(out, jr)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return out, nil
}

func (s *MemoryHierarchyStore) ReviewJoinRequest(_ context.Context, workspaceID, reqID string, approve bool, reviewerID string) (JoinRequest, string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	jr, ok := s.joinReqs[reqID]
	if !ok || jr.WorkspaceID != workspaceID {
		return JoinRequest{}, "", ErrNotFound
	}
	if jr.Status != "pending_approval" {
		return JoinRequest{}, "", ErrJoinAlreadyFinal
	}
	now := time.Now().UTC()
	jr.ReviewedBy = reviewerID
	jr.ReviewedAt = &now
	claimSecret := ""
	if approve {
		jr.Status = "approved"
		if jr.RequestType == "agent" {
			claimSecret = "aegis_claim_" + randomSecret(24)
		}
	} else {
		jr.Status = "rejected"
	}
	s.joinReqs[reqID] = jr
	return jr, claimSecret, nil
}

// PostgresHierarchyStore implements HierarchyInviteStore against migration 0055.
type PostgresHierarchyStore struct {
	pool *pgxpool.Pool
}

func NewPostgresHierarchyStore(pool *pgxpool.Pool) *PostgresHierarchyStore {
	return &PostgresHierarchyStore{pool: pool}
}

func (s *PostgresHierarchyStore) GetOrgChart(ctx context.Context, workspaceID string) (OrgChart, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT workspace_id, subordinate_id, manager_id, updated_by, updated_at
		FROM org_reporting_edges
		WHERE workspace_id = $1
		ORDER BY subordinate_id ASC
	`, workspaceID)
	if err != nil {
		return OrgChart{}, err
	}
	defer rows.Close()
	edges := make([]ReportingEdge, 0)
	for rows.Next() {
		var e ReportingEdge
		if err := rows.Scan(&e.WorkspaceID, &e.SubordinateID, &e.ManagerID, &e.UpdatedBy, &e.UpdatedAt); err != nil {
			return OrgChart{}, err
		}
		edges = append(edges, e)
	}
	return buildOrgChart(workspaceID, edges), rows.Err()
}

func (s *PostgresHierarchyStore) SetManager(ctx context.Context, workspaceID, subordinateID, managerID, actorID string) (ReportingEdge, error) {
	sub := strings.TrimSpace(subordinateID)
	mgr := strings.TrimSpace(managerID)
	if workspaceID == "" || sub == "" || mgr == "" {
		return ReportingEdge{}, fmt.Errorf("%w: subordinate_id and manager_id required", ErrInvalidInput)
	}
	chart, err := s.GetOrgChart(ctx, workspaceID)
	if err != nil {
		return ReportingEdge{}, err
	}
	parent := map[string]string{}
	for _, e := range chart.Edges {
		parent[e.SubordinateID] = e.ManagerID
	}
	if wouldCreateCycle(parent, sub, mgr) {
		return ReportingEdge{}, ErrOrgCycle
	}
	var saved ReportingEdge
	err = s.pool.QueryRow(ctx, `
		INSERT INTO org_reporting_edges (workspace_id, subordinate_id, manager_id, updated_by)
		VALUES ($1, $2, $3, $4)
		ON CONFLICT (workspace_id, subordinate_id)
		DO UPDATE SET manager_id = EXCLUDED.manager_id, updated_by = EXCLUDED.updated_by, updated_at = NOW()
		RETURNING workspace_id, subordinate_id, manager_id, updated_by, updated_at
	`, workspaceID, sub, mgr, actorID).Scan(
		&saved.WorkspaceID, &saved.SubordinateID, &saved.ManagerID, &saved.UpdatedBy, &saved.UpdatedAt,
	)
	return saved, err
}

func (s *PostgresHierarchyStore) RemoveManager(ctx context.Context, workspaceID, subordinateID string) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM org_reporting_edges WHERE workspace_id = $1 AND subordinate_id = $2
	`, workspaceID, strings.TrimSpace(subordinateID))
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresHierarchyStore) CreateInvite(ctx context.Context, inv WorkspaceInvite) (WorkspaceInvite, string, error) {
	if inv.WorkspaceID == "" {
		return WorkspaceInvite{}, "", fmt.Errorf("%w: workspace_id required", ErrInvalidInput)
	}
	if inv.AllowedJoinTypes == "" {
		inv.AllowedJoinTypes = "both"
	}
	if inv.DefaultRole == "" {
		inv.DefaultRole = RoleOperator
	}
	if !ValidWorkspaceRole(inv.DefaultRole) {
		return WorkspaceInvite{}, "", fmt.Errorf("%w: invalid default_role", ErrInvalidInput)
	}
	if inv.DefaultGrants == nil {
		inv.DefaultGrants = []string{}
	}
	if inv.ExpiresAt.IsZero() {
		inv.ExpiresAt = time.Now().UTC().Add(72 * time.Hour)
	}
	if inv.ID == "" {
		inv.ID = newID("inv")
	}
	raw := "aegis_inv_" + randomSecret(24)
	h := hashToken(raw)
	grantsJSON, _ := json.Marshal(inv.DefaultGrants)

	var saved WorkspaceInvite
	var rawGrants []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO workspace_invites (id, workspace_id, token_hash, allowed_join_types, default_role, default_grants, expires_at, invited_by)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
		RETURNING id, workspace_id, allowed_join_types, default_role, default_grants, expires_at, invited_by, revoked_at, accepted_at, created_at
	`, inv.ID, inv.WorkspaceID, h, inv.AllowedJoinTypes, inv.DefaultRole, grantsJSON, inv.ExpiresAt, inv.InvitedBy).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.AllowedJoinTypes, &saved.DefaultRole, &rawGrants, &saved.ExpiresAt, &saved.InvitedBy, &saved.RevokedAt, &saved.AcceptedAt, &saved.CreatedAt,
	)
	if err != nil {
		return WorkspaceInvite{}, "", err
	}
	saved.DefaultGrants = []string{}
	if len(rawGrants) > 0 {
		_ = json.Unmarshal(rawGrants, &saved.DefaultGrants)
	}
	return saved, raw, nil
}

func (s *PostgresHierarchyStore) ListInvites(ctx context.Context, workspaceID string) ([]WorkspaceInvite, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, allowed_join_types, default_role, default_grants, expires_at, invited_by, revoked_at, accepted_at, created_at
		FROM workspace_invites
		WHERE workspace_id = $1
		ORDER BY created_at DESC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]WorkspaceInvite, 0)
	for rows.Next() {
		var inv WorkspaceInvite
		var rawGrants []byte
		if err := rows.Scan(&inv.ID, &inv.WorkspaceID, &inv.AllowedJoinTypes, &inv.DefaultRole, &rawGrants, &inv.ExpiresAt, &inv.InvitedBy, &inv.RevokedAt, &inv.AcceptedAt, &inv.CreatedAt); err != nil {
			return nil, err
		}
		inv.DefaultGrants = []string{}
		if len(rawGrants) > 0 {
			_ = json.Unmarshal(rawGrants, &inv.DefaultGrants)
		}
		out = append(out, inv)
	}
	return out, rows.Err()
}

func (s *PostgresHierarchyStore) RevokeInvite(ctx context.Context, workspaceID, inviteID string) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE workspace_invites SET revoked_at = NOW()
		WHERE workspace_id = $1 AND id = $2 AND revoked_at IS NULL
	`, workspaceID, inviteID)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *PostgresHierarchyStore) AcceptInvite(ctx context.Context, rawToken string, in AcceptInviteInput) (JoinRequest, WorkspaceInvite, error) {
	h := hashToken(rawToken)
	var inv WorkspaceInvite
	var rawGrants []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, allowed_join_types, default_role, default_grants, expires_at, invited_by, revoked_at, accepted_at, created_at
		FROM workspace_invites
		WHERE token_hash = $1
	`, h).Scan(
		&inv.ID, &inv.WorkspaceID, &inv.AllowedJoinTypes, &inv.DefaultRole, &rawGrants, &inv.ExpiresAt, &inv.InvitedBy, &inv.RevokedAt, &inv.AcceptedAt, &inv.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	if err != nil {
		return JoinRequest{}, WorkspaceInvite{}, err
	}
	inv.DefaultGrants = []string{}
	if len(rawGrants) > 0 {
		_ = json.Unmarshal(rawGrants, &inv.DefaultGrants)
	}
	now := time.Now().UTC()
	if inv.RevokedAt != nil || inv.AcceptedAt != nil || now.After(inv.ExpiresAt) {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	reqType := strings.TrimSpace(in.RequestType)
	if reqType == "" {
		reqType = "human"
	}
	if reqType != "human" && reqType != "agent" {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	if inv.AllowedJoinTypes != "both" && inv.AllowedJoinTypes != reqType {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE workspace_invites SET accepted_at = NOW()
		WHERE id = $1 AND accepted_at IS NULL AND revoked_at IS NULL
	`, inv.ID)
	if err != nil {
		return JoinRequest{}, WorkspaceInvite{}, err
	}
	if tag.RowsAffected() == 0 {
		return JoinRequest{}, WorkspaceInvite{}, ErrInviteInvalid
	}
	inv.AcceptedAt = &now

	status := "pending_approval"
	var reviewedAt *time.Time
	if reqType == "human" {
		status = "approved"
		reviewedAt = &now
	}
	jrID := newID("jreq")
	var jr JoinRequest
	err = s.pool.QueryRow(ctx, `
		INSERT INTO join_requests (id, invite_id, workspace_id, request_type, status, principal_id, email_snapshot, agent_name, capabilities, reviewed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
		RETURNING id, invite_id, workspace_id, request_type, status, principal_id, email_snapshot, agent_name, capabilities, reviewed_by, reviewed_at, created_at
	`, jrID, inv.ID, inv.WorkspaceID, reqType, status, strings.TrimSpace(in.PrincipalID), strings.TrimSpace(in.EmailSnapshot), strings.TrimSpace(in.AgentName), strings.TrimSpace(in.Capabilities), reviewedAt).Scan(
		&jr.ID, &jr.InviteID, &jr.WorkspaceID, &jr.RequestType, &jr.Status, &jr.PrincipalID, &jr.EmailSnapshot, &jr.AgentName, &jr.Capabilities, &jr.ReviewedBy, &jr.ReviewedAt, &jr.CreatedAt,
	)
	return jr, inv, err
}

func (s *PostgresHierarchyStore) ListJoinRequests(ctx context.Context, workspaceID, status string) ([]JoinRequest, error) {
	q := `
		SELECT id, invite_id, workspace_id, request_type, status, principal_id, email_snapshot, agent_name, capabilities, reviewed_by, reviewed_at, created_at
		FROM join_requests
		WHERE workspace_id = $1
	`
	args := []any{workspaceID}
	if status != "" {
		q += ` AND status = $2`
		args = append(args, status)
	}
	q += ` ORDER BY created_at DESC`
	rows, err := s.pool.Query(ctx, q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make([]JoinRequest, 0)
	for rows.Next() {
		var jr JoinRequest
		if err := rows.Scan(&jr.ID, &jr.InviteID, &jr.WorkspaceID, &jr.RequestType, &jr.Status, &jr.PrincipalID, &jr.EmailSnapshot, &jr.AgentName, &jr.Capabilities, &jr.ReviewedBy, &jr.ReviewedAt, &jr.CreatedAt); err != nil {
			return nil, err
		}
		out = append(out, jr)
	}
	return out, rows.Err()
}

func (s *PostgresHierarchyStore) ReviewJoinRequest(ctx context.Context, workspaceID, reqID string, approve bool, reviewerID string) (JoinRequest, string, error) {
	var curStatus, reqType string
	err := s.pool.QueryRow(ctx, `
		SELECT status, request_type FROM join_requests WHERE workspace_id = $1 AND id = $2
	`, workspaceID, reqID).Scan(&curStatus, &reqType)
	if errors.Is(err, pgx.ErrNoRows) {
		return JoinRequest{}, "", ErrNotFound
	}
	if err != nil {
		return JoinRequest{}, "", err
	}
	if curStatus != "pending_approval" {
		return JoinRequest{}, "", ErrJoinAlreadyFinal
	}
	newStatus := "rejected"
	claimSecret := ""
	var claimHash *string
	var claimExp *time.Time
	if approve {
		newStatus = "approved"
		if reqType == "agent" {
			claimSecret = "aegis_claim_" + randomSecret(24)
			h := hashToken(claimSecret)
			claimHash = &h
			exp := time.Now().UTC().Add(1 * time.Hour)
			claimExp = &exp
		}
	}
	var jr JoinRequest
	err = s.pool.QueryRow(ctx, `
		UPDATE join_requests
		SET status = $3, reviewed_by = $4, reviewed_at = NOW(),
		    claim_secret_hash = COALESCE($5, claim_secret_hash),
		    claim_secret_expires_at = COALESCE($6, claim_secret_expires_at)
		WHERE workspace_id = $1 AND id = $2 AND status = 'pending_approval'
		RETURNING id, invite_id, workspace_id, request_type, status, principal_id, email_snapshot, agent_name, capabilities, reviewed_by, reviewed_at, created_at
	`, workspaceID, reqID, newStatus, reviewerID, claimHash, claimExp).Scan(
		&jr.ID, &jr.InviteID, &jr.WorkspaceID, &jr.RequestType, &jr.Status, &jr.PrincipalID, &jr.EmailSnapshot, &jr.AgentName, &jr.Capabilities, &jr.ReviewedBy, &jr.ReviewedAt, &jr.CreatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return JoinRequest{}, "", ErrJoinAlreadyFinal
	}
	return jr, claimSecret, err
}
