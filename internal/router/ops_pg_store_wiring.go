package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/jackc/pgx/v5"
)

// PopNextRunFollowup atomically claims and removes the oldest non-paused
// follow-up for runID from Postgres 0024 run_followup_queue.
func (s *OpsPGStore) PopNextRunFollowup(ctx context.Context, runID string) (PGRunFollowup, bool, error) {
	if s == nil || s.pool == nil || runID == "" {
		return PGRunFollowup{}, false, nil
	}
	var it PGRunFollowup
	err := s.pool.QueryRow(ctx,
		`DELETE FROM run_followup_queue
		 WHERE id = (
			SELECT id FROM run_followup_queue
			WHERE run_id = $1 AND paused = FALSE
			ORDER BY created_at ASC
			LIMIT 1
			FOR UPDATE SKIP LOCKED
		 )
		 RETURNING id, run_id, body_text, COALESCE(author,''), busy_mode, paused, created_at`,
		runID,
	).Scan(&it.ID, &it.RunID, &it.Text, &it.Author, &it.BusyMode, &it.Paused, &it.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PGRunFollowup{}, false, nil
	}
	if err != nil {
		return PGRunFollowup{}, false, err
	}
	return it, true, nil
}

// ListPendingFollowupRunIDs returns distinct run_ids with queued, non-paused
// follow-up items in Postgres 0024 run_followup_queue.
func (s *OpsPGStore) ListPendingFollowupRunIDs(ctx context.Context, limit int) ([]string, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	rows, err := s.pool.Query(ctx,
		`SELECT run_id FROM run_followup_queue
		 WHERE paused = FALSE
		 GROUP BY run_id
		 ORDER BY MIN(created_at) ASC
		 LIMIT $1`,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// GetApprovalAutoPolicy reads the per-agent auto-approve policy from Postgres
// 0024 approval_automation_policies. Fails closed (false) if absent.
func (s *OpsPGStore) GetApprovalAutoPolicy(ctx context.Context, agentID string) (bool, error) {
	if s == nil || s.pool == nil || agentID == "" {
		return false, nil
	}
	var allow bool
	err := s.pool.QueryRow(ctx,
		`SELECT auto_approve FROM approval_automation_policies WHERE agent_id = $1`,
		agentID,
	).Scan(&allow)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return allow, err
}

// SetApprovalAutoPolicy persists the per-agent auto-approve policy in Postgres
// 0024 approval_automation_policies.
func (s *OpsPGStore) SetApprovalAutoPolicy(ctx context.Context, agentID string, allow bool) error {
	if s == nil || s.pool == nil {
		return nil
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO approval_automation_policies (agent_id, auto_approve, schema_version, updated_at)
		 VALUES ($1, $2, 3, NOW())
		 ON CONFLICT (agent_id) DO UPDATE SET
			auto_approve = EXCLUDED.auto_approve,
			updated_at = NOW()`,
		agentID, allow,
	)
	return err
}

// UpsertMCPServer persists an MCPServerSpec into Postgres 0024 mcp_servers.
func (s *OpsPGStore) UpsertMCPServer(ctx context.Context, spec MCPServerSpec) error {
	if s == nil || s.pool == nil {
		return nil
	}
	argsJSON, _ := json.Marshal(spec.Args)
	if len(spec.Args) == 0 {
		argsJSON = []byte("[]")
	}
	envJSON, _ := json.Marshal(spec.Env)
	if len(spec.Env) == 0 {
		envJSON = []byte("{}")
	}
	hdrJSON, _ := json.Marshal(spec.Headers)
	if len(spec.Headers) == 0 {
		hdrJSON = []byte("{}")
	}
	allowJSON, _ := json.Marshal(spec.ToolAllowlist)
	if len(spec.ToolAllowlist) == 0 {
		allowJSON = []byte("[]")
	}
	denyJSON, _ := json.Marshal(spec.ToolDenylist)
	if len(spec.ToolDenylist) == 0 {
		denyJSON = []byte("[]")
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO mcp_servers (name, transport, command, args, url, env_refs, header_refs, tool_allowlist, tool_denylist, enabled, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NOW())
		 ON CONFLICT (name) DO UPDATE SET
			transport = EXCLUDED.transport,
			command = EXCLUDED.command,
			args = EXCLUDED.args,
			url = EXCLUDED.url,
			env_refs = EXCLUDED.env_refs,
			header_refs = EXCLUDED.header_refs,
			tool_allowlist = EXCLUDED.tool_allowlist,
			tool_denylist = EXCLUDED.tool_denylist,
			enabled = EXCLUDED.enabled,
			updated_at = NOW()`,
		spec.Name, spec.Transport, spec.Command, argsJSON, spec.URL,
		envJSON, hdrJSON, allowJSON, denyJSON, spec.Enabled,
	)
	return err
}

// DeleteMCPServer removes an MCP server from Postgres 0024 mcp_servers.
func (s *OpsPGStore) DeleteMCPServer(ctx context.Context, name string) (bool, error) {
	if s == nil || s.pool == nil {
		return false, nil
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM mcp_servers WHERE name = $1`, name)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// ListMCPServers loads all configured MCP servers from Postgres 0024 mcp_servers.
func (s *OpsPGStore) ListMCPServers(ctx context.Context) ([]MCPServerSpec, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT name, transport, COALESCE(command,''), args, COALESCE(url,''),
		        env_refs, header_refs, tool_allowlist, tool_denylist, enabled
		 FROM mcp_servers
		 ORDER BY name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MCPServerSpec
	for rows.Next() {
		var sp MCPServerSpec
		var argsRaw, envRaw, hdrRaw, allowRaw, denyRaw []byte
		if err := rows.Scan(
			&sp.Name, &sp.Transport, &sp.Command, &argsRaw, &sp.URL,
			&envRaw, &hdrRaw, &allowRaw, &denyRaw, &sp.Enabled,
		); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(argsRaw, &sp.Args)
		_ = json.Unmarshal(envRaw, &sp.Env)
		_ = json.Unmarshal(hdrRaw, &sp.Headers)
		_ = json.Unmarshal(allowRaw, &sp.ToolAllowlist)
		_ = json.Unmarshal(denyRaw, &sp.ToolDenylist)
		out = append(out, sp)
	}
	return out, rows.Err()
}

// CheckMCPAgentGrant returns (allowed, configured, err) for (agentID, serverName)
// in Postgres 0024 mcp_agent_grants.
func (s *OpsPGStore) CheckMCPAgentGrant(ctx context.Context, agentID, serverName string) (bool, bool, error) {
	if s == nil || s.pool == nil || agentID == "" || serverName == "" {
		return false, false, nil
	}
	var allowed bool
	err := s.pool.QueryRow(ctx,
		`SELECT allowed FROM mcp_agent_grants WHERE agent_id = $1 AND server_name = $2`,
		agentID, serverName,
	).Scan(&allowed)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return allowed, true, nil
}

// ListMCPAgentGrants returns all persisted per-agent MCP access grants from
// Postgres 0024 mcp_agent_grants.
func (s *OpsPGStore) ListMCPAgentGrants(ctx context.Context) ([]MCPAgentGrant, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT agent_id, server_name, allowed
		 FROM mcp_agent_grants
		 ORDER BY agent_id ASC, server_name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MCPAgentGrant{}
	for rows.Next() {
		var g MCPAgentGrant
		if err := rows.Scan(&g.AgentID, &g.ServerName, &g.Allowed); err != nil {
			return nil, err
		}
		out = append(out, g)
	}
	return out, rows.Err()
}

// --- 0024 oauth_relay_sessions ---

func (s *OpsPGStore) CreateOAuthRelaySession(ctx context.Context, sess OAuthRelaySession) error {
	if s == nil || s.pool == nil {
		return nil
	}
	if sess.CreatedAt.IsZero() {
		sess.CreatedAt = time.Now().UTC()
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM oauth_relay_sessions WHERE expires_at <= $1`, sess.CreatedAt)
	_, err := s.pool.Exec(ctx,
		`INSERT INTO oauth_relay_sessions (state, node_id, provider, completed, created_at, expires_at)
		 VALUES ($1, $2, $3, FALSE, $4, $5)`,
		sess.State, sess.NodeID, sess.Provider, sess.CreatedAt, sess.ExpiresAt,
	)
	return err
}

func (s *OpsPGStore) CompleteOAuthRelaySession(ctx context.Context, state, code, oauthErr string, now time.Time) (OAuthRelaySession, error) {
	if s == nil || s.pool == nil {
		return OAuthRelaySession{}, ErrRelayNotFound
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out OAuthRelaySession
	err := s.pool.QueryRow(ctx,
		`SELECT state, node_id, provider, completed, COALESCE(code_ref,''), COALESCE(error_text,''), created_at, expires_at
		 FROM oauth_relay_sessions WHERE state = $1`,
		state,
	).Scan(&out.State, &out.NodeID, &out.Provider, &out.Completed, &out.Code, &out.Error, &out.CreatedAt, &out.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthRelaySession{}, ErrRelayNotFound
	}
	if err != nil {
		return OAuthRelaySession{}, err
	}
	if !out.ExpiresAt.After(now) {
		_, _ = s.pool.Exec(ctx, `DELETE FROM oauth_relay_sessions WHERE state = $1`, state)
		return OAuthRelaySession{}, ErrRelayExpired
	}
	if out.Completed {
		return OAuthRelaySession{}, ErrRelayUsed
	}
	err = s.pool.QueryRow(ctx,
		`UPDATE oauth_relay_sessions
		 SET completed = TRUE, code_ref = $2, error_text = $3
		 WHERE state = $1 AND completed = FALSE AND expires_at > $4
		 RETURNING state, node_id, provider, completed, COALESCE(code_ref,''), COALESCE(error_text,''), created_at, expires_at`,
		state, code, oauthErr, now,
	).Scan(&out.State, &out.NodeID, &out.Provider, &out.Completed, &out.Code, &out.Error, &out.CreatedAt, &out.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthRelaySession{}, ErrRelayUsed
	}
	return out, err
}

func (s *OpsPGStore) ConsumeOAuthRelaySession(ctx context.Context, state string, now time.Time) (OAuthRelaySession, error) {
	if s == nil || s.pool == nil {
		return OAuthRelaySession{}, ErrRelayNotFound
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	var out OAuthRelaySession
	err := s.pool.QueryRow(ctx,
		`SELECT state, node_id, provider, completed, COALESCE(code_ref,''), COALESCE(error_text,''), created_at, expires_at
		 FROM oauth_relay_sessions WHERE state = $1`,
		state,
	).Scan(&out.State, &out.NodeID, &out.Provider, &out.Completed, &out.Code, &out.Error, &out.CreatedAt, &out.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return OAuthRelaySession{}, ErrRelayNotFound
	}
	if err != nil {
		return OAuthRelaySession{}, err
	}
	if !out.ExpiresAt.After(now) {
		_, _ = s.pool.Exec(ctx, `DELETE FROM oauth_relay_sessions WHERE state = $1`, state)
		return OAuthRelaySession{}, ErrRelayExpired
	}
	if out.Completed {
		tag, derr := s.pool.Exec(ctx, `DELETE FROM oauth_relay_sessions WHERE state = $1 AND completed = TRUE AND expires_at > $2`, state, now)
		if derr != nil {
			return OAuthRelaySession{}, derr
		}
		if tag.RowsAffected() == 0 {
			return OAuthRelaySession{}, ErrRelayNotFound
		}
	}
	return out, nil
}

// SchemaVersionStatus queries Postgres schema_migrations for the current
// migration version, reconciles against marker tables from 0024-0027 if DDL
// was applied outside schema_migrations, and checks pg_index for invalid indexes
// (#169, #265, #270).
func (s *OpsPGStore) SchemaVersionStatus(ctx context.Context) (currentVersion int, invalidIndexes []string, err error) {
	if s == nil || s.pool == nil {
		return 0, nil, nil
	}
	err = s.pool.QueryRow(ctx, `SELECT COALESCE(MAX(version::bigint), 0) FROM schema_migrations`).Scan(&currentVersion)
	if err != nil {
		if isUndefinedTable(err) {
			return 0, nil, nil
		}
		return 0, nil, err
	}
	// If migrations 0024-0027 were applied directly via psql without inserting
	// into schema_migrations, detect their presence from canonical marker tables
	// so ops-status.schema_check reflects the live schema accurately.
	if currentVersion < 27 {
		markerChecks := []struct {
			ver   int
			table string
		}{
			{24, "public.approval_cards"},
			{25, "public.retention_policies"},
			{26, "public.agent_notification_levels"},
			{27, "public.operator_presence_sessions"},
		}
		for _, mc := range markerChecks {
			if mc.ver <= currentVersion {
				continue
			}
			var reg *string
			if qerr := s.pool.QueryRow(ctx, `SELECT to_regclass($1)::text`, mc.table).Scan(&reg); qerr == nil && reg != nil && *reg != "" {
				currentVersion = mc.ver
			} else {
				break
			}
		}
	}
	rows, ierr := s.pool.Query(ctx, `SELECT indexrelid::regclass::text FROM pg_index WHERE NOT indisvalid`)
	if ierr == nil {
		defer rows.Close()
		for rows.Next() {
			var name string
			if serr := rows.Scan(&name); serr == nil && name != "" {
				invalidIndexes = append(invalidIndexes, name)
			}
		}
	}
	return currentVersion, invalidIndexes, nil
}

func (s *OpsPGStore) PruneExpiredOAuthRelaySessions(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.pool == nil {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM oauth_relay_sessions WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- 0024 non_secret_state_snapshots ---

func (s *OpsPGStore) SaveStateSnapshot(ctx context.Context, snap cluster.NonSecretStateSnapshot) error {
	if s == nil || s.pool == nil {
		return nil
	}
	if snap.WrittenAt.IsZero() {
		snap.WrittenAt = time.Now().UTC()
	}
	sessJSON, _ := json.Marshal(snap.RevokedSessions)
	if len(snap.RevokedSessions) == 0 {
		sessJSON = []byte("[]")
	}
	prinJSON, _ := json.Marshal(snap.RevokedPrincipals)
	if len(snap.RevokedPrincipals) == 0 {
		prinJSON = []byte("[]")
	}
	_, err := s.pool.Exec(ctx,
		`INSERT INTO non_secret_state_snapshots (written_at, revoked_sessions, revoked_principals, cutoff_unix)
		 VALUES ($1, $2, $3, $4)`,
		snap.WrittenAt, sessJSON, prinJSON, snap.CutoffUnix,
	)
	return err
}

func (s *OpsPGStore) LatestStateSnapshot(ctx context.Context) (cluster.NonSecretStateSnapshot, bool, error) {
	if s == nil || s.pool == nil {
		return cluster.NonSecretStateSnapshot{}, false, nil
	}
	var snap cluster.NonSecretStateSnapshot
	var sessRaw, prinRaw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT written_at, revoked_sessions, revoked_principals, cutoff_unix
		 FROM non_secret_state_snapshots ORDER BY id DESC LIMIT 1`,
	).Scan(&snap.WrittenAt, &sessRaw, &prinRaw, &snap.CutoffUnix)
	if errors.Is(err, pgx.ErrNoRows) {
		return cluster.NonSecretStateSnapshot{}, false, nil
	}
	if err != nil {
		return cluster.NonSecretStateSnapshot{}, false, err
	}
	_ = json.Unmarshal(sessRaw, &snap.RevokedSessions)
	_ = json.Unmarshal(prinRaw, &snap.RevokedPrincipals)
	return snap, true, nil
}

// --- 0024 branch_claims ---

type PGBranchClaim struct {
	ID         string    `json:"id"`
	Repo       string    `json:"repo"`
	Branch     string    `json:"branch"`
	OwnerRunID string    `json:"owner_run_id"`
	ClaimedAt  time.Time `json:"claimed_at"`
}

var ErrBranchClaimConflict = errors.New("branch already claimed by another run")

func branchClaimID(repo, branch string) string {
	return url.PathEscape(strings.ToLower(strings.TrimSpace(repo))) + "::" + url.PathEscape(strings.TrimSpace(branch))
}

func parseBranchClaimID(id string) (repo, branch string, ok bool) {
	decoded, err := url.PathUnescape(id)
	if err != nil {
		decoded = id
	}
	if parts := strings.SplitN(decoded, "::", 2); len(parts) == 2 {
		r, _ := url.PathUnescape(parts[0])
		b, _ := url.PathUnescape(parts[1])
		return strings.TrimSpace(r), strings.TrimSpace(b), r != "" && b != ""
	}
	if parts := strings.SplitN(decoded, ":", 2); len(parts) == 2 {
		return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1]), parts[0] != "" && parts[1] != ""
	}
	return "", "", false
}

func (s *OpsPGStore) ListBranchClaims(ctx context.Context) ([]PGBranchClaim, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT repo, branch, owner_run_id, claimed_at
		 FROM branch_claims ORDER BY claimed_at DESC, repo ASC, branch ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGBranchClaim{}
	for rows.Next() {
		var it PGBranchClaim
		if err := rows.Scan(&it.Repo, &it.Branch, &it.OwnerRunID, &it.ClaimedAt); err != nil {
			return nil, err
		}
		it.ID = branchClaimID(it.Repo, it.Branch)
		out = append(out, it)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) ClaimBranch(ctx context.Context, repo, branch, ownerRunID string) (PGBranchClaim, error) {
	repo = strings.ToLower(strings.TrimSpace(repo))
	branch = strings.TrimSpace(branch)
	ownerRunID = strings.TrimSpace(ownerRunID)
	if repo == "" || branch == "" || ownerRunID == "" {
		return PGBranchClaim{}, fmt.Errorf("repo, branch, and owner_run_id required")
	}
	var out PGBranchClaim
	err := s.pool.QueryRow(ctx,
		`INSERT INTO branch_claims (repo, branch, owner_run_id, claimed_at)
		 VALUES ($1, $2, $3, NOW())
		 ON CONFLICT (repo, branch) DO UPDATE
		   SET claimed_at = branch_claims.claimed_at
		   WHERE branch_claims.owner_run_id = EXCLUDED.owner_run_id
		 RETURNING repo, branch, owner_run_id, claimed_at`,
		repo, branch, ownerRunID,
	).Scan(&out.Repo, &out.Branch, &out.OwnerRunID, &out.ClaimedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PGBranchClaim{}, ErrBranchClaimConflict
	}
	if err != nil {
		return PGBranchClaim{}, err
	}
	out.ID = branchClaimID(out.Repo, out.Branch)
	return out, nil
}

func (s *OpsPGStore) DeleteBranchClaim(ctx context.Context, id string) (bool, error) {
	if s == nil || s.pool == nil {
		return false, nil
	}
	if repo, branch, ok := parseBranchClaimID(id); ok {
		tag, err := s.pool.Exec(ctx,
			`DELETE FROM branch_claims WHERE LOWER(repo) = LOWER($1) AND branch = $2`,
			repo, branch,
		)
		if err != nil {
			return false, err
		}
		return tag.RowsAffected() > 0, nil
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM branch_claims WHERE owner_run_id = $1`, strings.TrimSpace(id))
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// --- 0024 local_skill_revisions & local_skill_installs ---

func (s *OpsPGStore) ListSkillRevisions(ctx context.Context) ([]worker.SkillRevision, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT skill_id, revision, sha256, bundle_path
		 FROM local_skill_revisions ORDER BY skill_id ASC, revision DESC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []worker.SkillRevision{}
	for rows.Next() {
		var r worker.SkillRevision
		if err := rows.Scan(&r.SkillID, &r.Revision, &r.SHA256, &r.Path); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) ListSkillInstalls(ctx context.Context) ([]worker.InstalledSkill, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT agent_id, skill_id, revision, sha256, local_sha256
		 FROM local_skill_installs ORDER BY updated_at DESC, agent_id ASC, skill_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []worker.InstalledSkill{}
	for rows.Next() {
		var r worker.InstalledSkill
		if err := rows.Scan(&r.AgentID, &r.SkillID, &r.Revision, &r.SHA256, &r.LocalSHA256); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) InsertSkillRevision(ctx context.Context, skillID, sha256Hex, bundlePath string) (worker.SkillRevision, error) {
	if s == nil || s.pool == nil {
		return worker.SkillRevision{}, fmt.Errorf("postgres unavailable")
	}
	var out worker.SkillRevision
	err := s.pool.QueryRow(ctx,
		`INSERT INTO local_skill_revisions (skill_id, revision, sha256, bundle_path, created_at)
		 VALUES ($1, COALESCE((SELECT MAX(revision) FROM local_skill_revisions WHERE skill_id = $1), 0) + 1, $2, $3, NOW())
		 RETURNING skill_id, revision, sha256, bundle_path`,
		skillID, sha256Hex, bundlePath,
	).Scan(&out.SkillID, &out.Revision, &out.SHA256, &out.Path)
	return out, err
}

func (s *OpsPGStore) InstallSkillRevision(ctx context.Context, agentID, skillID string, revision int, currentLocalSHA string) (worker.InstalledSkill, error) {
	if s == nil || s.pool == nil {
		return worker.InstalledSkill{}, fmt.Errorf("postgres unavailable")
	}
	var target worker.SkillRevision
	var err error
	if revision > 0 {
		err = s.pool.QueryRow(ctx,
			`SELECT skill_id, revision, sha256, bundle_path
			 FROM local_skill_revisions WHERE skill_id = $1 AND revision = $2`,
			skillID, revision,
		).Scan(&target.SkillID, &target.Revision, &target.SHA256, &target.Path)
	} else {
		err = s.pool.QueryRow(ctx,
			`SELECT skill_id, revision, sha256, bundle_path
			 FROM local_skill_revisions WHERE skill_id = $1 ORDER BY revision DESC LIMIT 1`,
			skillID,
		).Scan(&target.SkillID, &target.Revision, &target.SHA256, &target.Path)
	}
	if errors.Is(err, pgx.ErrNoRows) {
		return worker.InstalledSkill{}, fmt.Errorf("skill %q revision %d not found", skillID, revision)
	}
	if err != nil {
		return worker.InstalledSkill{}, err
	}
	if currentLocalSHA != "" {
		var prevSHA string
		perr := s.pool.QueryRow(ctx,
			`SELECT sha256 FROM local_skill_installs WHERE agent_id = $1 AND skill_id = $2`,
			agentID, skillID,
		).Scan(&prevSHA)
		if perr == nil && currentLocalSHA != prevSHA {
			return worker.InstalledSkill{}, worker.ErrLocalModification
		}
	}
	var inst worker.InstalledSkill
	err = s.pool.QueryRow(ctx,
		`INSERT INTO local_skill_installs (agent_id, skill_id, revision, sha256, local_sha256, updated_at)
		 VALUES ($1, $2, $3, $4, $4, NOW())
		 ON CONFLICT (agent_id, skill_id) DO UPDATE
		   SET revision = EXCLUDED.revision,
		       sha256 = EXCLUDED.sha256,
		       local_sha256 = EXCLUDED.local_sha256,
		       updated_at = NOW()
		 RETURNING agent_id, skill_id, revision, sha256, local_sha256`,
		agentID, skillID, target.Revision, target.SHA256,
	).Scan(&inst.AgentID, &inst.SkillID, &inst.Revision, &inst.SHA256, &inst.LocalSHA256)
	return inst, err
}

// --- 0025 retention_policies ---

type PGRetentionPolicy struct {
	TableName string    `json:"table_name"`
	TTLHours  int       `json:"ttl_hours"`
	Enabled   bool      `json:"enabled"`
	UpdatedAt time.Time `json:"updated_at"`
}

var (
	ErrInvalidRetentionTable = errors.New("unknown retention table_name")
	ErrInvalidRetentionTTL   = errors.New("ttl_hours must be > 0")
)

func (s *OpsPGStore) ListRetentionPolicies(ctx context.Context) ([]PGRetentionPolicy, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT table_name, ttl_hours, enabled, updated_at
		 FROM retention_policies ORDER BY table_name ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGRetentionPolicy{}
	for rows.Next() {
		var p PGRetentionPolicy
		if err := rows.Scan(&p.TableName, &p.TTLHours, &p.Enabled, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) UpsertRetentionPolicy(ctx context.Context, tableName string, ttlHours int) (PGRetentionPolicy, error) {
	tableName = strings.TrimSpace(tableName)
	if !IsAllowedRetentionTable(tableName) {
		return PGRetentionPolicy{}, ErrInvalidRetentionTable
	}
	if ttlHours <= 0 {
		return PGRetentionPolicy{}, ErrInvalidRetentionTTL
	}
	if s == nil || s.pool == nil {
		return PGRetentionPolicy{}, fmt.Errorf("postgres unavailable")
	}
	var p PGRetentionPolicy
	err := s.pool.QueryRow(ctx,
		`INSERT INTO retention_policies (table_name, ttl_hours, enabled, updated_at)
		 VALUES ($1, $2, TRUE, NOW())
		 ON CONFLICT (table_name) DO UPDATE
		   SET ttl_hours = EXCLUDED.ttl_hours,
		       enabled = TRUE,
		       updated_at = NOW()
		 RETURNING table_name, ttl_hours, enabled, updated_at`,
		tableName, ttlHours,
	).Scan(&p.TableName, &p.TTLHours, &p.Enabled, &p.UpdatedAt)
	return p, err
}

// --- 0027 messaging_idempotency_keys ---

func (s *OpsPGStore) ClaimMessagingIdempotencyKey(ctx context.Context, key string, now time.Time, ttl time.Duration) (bool, error) {
	if s == nil || s.pool == nil || strings.TrimSpace(key) == "" {
		return true, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	if ttl <= 0 {
		ttl = 24 * time.Hour
	}
	_, _ = s.pool.Exec(ctx, `DELETE FROM messaging_idempotency_keys WHERE idem_key = $1 AND expires_at <= $2`, key, now)
	tag, err := s.pool.Exec(ctx,
		`INSERT INTO messaging_idempotency_keys (idem_key, expires_at, created_at)
		 VALUES ($1, $2, $3)
		 ON CONFLICT (idem_key) DO NOTHING`,
		key, now.Add(ttl), now,
	)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

func (s *OpsPGStore) PruneMessagingIdempotencyKeys(ctx context.Context, now time.Time) (int64, error) {
	if s == nil || s.pool == nil {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	tag, err := s.pool.Exec(ctx, `DELETE FROM messaging_idempotency_keys WHERE expires_at <= $1`, now)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}

// --- 0027 operator_presence_sessions ---

type PGOperatorPresence struct {
	OperatorID  string    `json:"operator_id"`
	State       string    `json:"state"`
	ClientKind  string    `json:"client_kind,omitempty"`
	ActiveRunID string    `json:"active_run_id,omitempty"`
	UpdatedAt   time.Time `json:"updated_at"`
}

var ErrInvalidPresenceState = errors.New("state must be one of: online, away, offline")

// ParsePresenceState strictly validates state against ('online', 'away', 'offline').
func ParsePresenceState(state string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(state)) {
	case "online":
		return "online", true
	case "away":
		return "away", true
	case "offline":
		return "offline", true
	default:
		return "", false
	}
}

func (s *OpsPGStore) ListOperatorPresence(ctx context.Context) ([]PGOperatorPresence, error) {
	if s == nil || s.pool == nil {
		return nil, nil
	}
	rows, err := s.pool.Query(ctx,
		`SELECT principal_id, state, last_seen_at
		 FROM operator_presence_sessions ORDER BY last_seen_at DESC, principal_id ASC`,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PGOperatorPresence{}
	for rows.Next() {
		var p PGOperatorPresence
		if err := rows.Scan(&p.OperatorID, &p.State, &p.UpdatedAt); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

func (s *OpsPGStore) UpsertOperatorPresence(ctx context.Context, operatorID, state string) (PGOperatorPresence, error) {
	operatorID = strings.TrimSpace(operatorID)
	if operatorID == "" {
		return PGOperatorPresence{}, fmt.Errorf("operator_id required")
	}
	st, ok := ParsePresenceState(state)
	if !ok {
		return PGOperatorPresence{}, ErrInvalidPresenceState
	}
	if s == nil || s.pool == nil {
		return PGOperatorPresence{}, fmt.Errorf("postgres unavailable")
	}
	var out PGOperatorPresence
	err := s.pool.QueryRow(ctx,
		`INSERT INTO operator_presence_sessions (principal_id, state, last_seen_at)
		 VALUES ($1, $2, NOW())
		 ON CONFLICT (principal_id) DO UPDATE
		   SET state = EXCLUDED.state,
		       last_seen_at = NOW()
		 RETURNING principal_id, state, last_seen_at`,
		operatorID, st,
	).Scan(&out.OperatorID, &out.State, &out.UpdatedAt)
	return out, err
}

func (s *OpsPGStore) GetOperatorPresence(ctx context.Context, operatorID string) (PGOperatorPresence, bool, error) {
	if s == nil || s.pool == nil || strings.TrimSpace(operatorID) == "" {
		return PGOperatorPresence{}, false, nil
	}
	var out PGOperatorPresence
	err := s.pool.QueryRow(ctx,
		`SELECT principal_id, state, last_seen_at
		 FROM operator_presence_sessions WHERE principal_id = $1`,
		operatorID,
	).Scan(&out.OperatorID, &out.State, &out.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return PGOperatorPresence{}, false, nil
	}
	if err != nil {
		return PGOperatorPresence{}, false, err
	}
	return out, true, nil
}
