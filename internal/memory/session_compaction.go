package memory

import (
	"context"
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

// ContextHashes tracks sha256 revisions of already-sent task description and
// comment bodies for PaperClip's Task Context Ownership delta contract.
type ContextHashes struct {
	DescriptionSHA256 string            `json:"description_sha256,omitempty"`
	CommentHashes     map[string]string `json:"comment_hashes,omitempty"`
}

// AdapterCompactionPolicy governs when a task session should rotate vs rely on
// the engine's native context management (PaperClip session-compaction.ts).
type AdapterCompactionPolicy struct {
	NativeContextManagement string `json:"native_context_management"` // confirmed | unknown | none
	MaxSessionRuns          int    `json:"max_session_runs"`
	MaxRawInputTokens       int64  `json:"max_raw_input_tokens"`
	MaxSessionAgeHours      int    `json:"max_session_age_hours"`
}

// RotationAdvice reports whether a session should rotate before its next run.
type RotationAdvice struct {
	ShouldRotate bool                    `json:"should_rotate"`
	Reason       string                  `json:"reason"`
	Policy       AdapterCompactionPolicy `json:"policy"`
}

// AgentTaskSession persists one (workspace, agent, adapter, task_key) session.
type AgentTaskSession struct {
	ID                    string         `json:"id"`
	WorkspaceID           string         `json:"workspace_id"`
	AgentID               string         `json:"agent_id"`
	AdapterType           string         `json:"adapter_type"`
	TaskKey               string         `json:"task_key"`
	SessionDisplayID      string         `json:"session_display_id,omitempty"`
	LastRunID             string         `json:"last_run_id,omitempty"`
	RunCount              int            `json:"run_count"`
	CumulativeInputTokens int64          `json:"cumulative_input_tokens"`
	ContextHashes         ContextHashes  `json:"context_hashes"`
	RotatedAt             *time.Time     `json:"rotated_at,omitempty"`
	CreatedAt             time.Time      `json:"created_at"`
	UpdatedAt             time.Time      `json:"updated_at"`
	RotationAdvice        RotationAdvice `json:"rotation_advice"`
}

// DefaultCompactionPolicyFor returns PaperClip-aligned adapter compaction defaults.
func DefaultCompactionPolicyFor(adapterType string) AdapterCompactionPolicy {
	switch strings.ToLower(strings.TrimSpace(adapterType)) {
	case "claude", "claude_local", "codex", "codex_local":
		return AdapterCompactionPolicy{
			NativeContextManagement: "confirmed",
			MaxSessionRuns:          0,
			MaxRawInputTokens:       0,
			MaxSessionAgeHours:      0,
		}
	default:
		return AdapterCompactionPolicy{
			NativeContextManagement: "unknown",
			MaxSessionRuns:          25,
			MaxRawInputTokens:       800_000,
			MaxSessionAgeHours:      72,
		}
	}
}

// EvaluateSessionRotation determines if an agent task session should rotate.
func EvaluateSessionRotation(sess AgentTaskSession, now time.Time) RotationAdvice {
	pol := DefaultCompactionPolicyFor(sess.AdapterType)
	if pol.NativeContextManagement == "confirmed" && pol.MaxSessionRuns == 0 && pol.MaxRawInputTokens == 0 && pol.MaxSessionAgeHours == 0 {
		return RotationAdvice{ShouldRotate: false, Reason: "adapter_native_managed", Policy: pol}
	}
	if pol.MaxSessionRuns > 0 && sess.RunCount >= pol.MaxSessionRuns {
		return RotationAdvice{ShouldRotate: true, Reason: "max_session_runs_exceeded", Policy: pol}
	}
	if pol.MaxRawInputTokens > 0 && sess.CumulativeInputTokens >= pol.MaxRawInputTokens {
		return RotationAdvice{ShouldRotate: true, Reason: "max_raw_input_tokens_exceeded", Policy: pol}
	}
	anchor := sess.CreatedAt
	if sess.RotatedAt != nil && sess.RotatedAt.After(anchor) {
		anchor = *sess.RotatedAt
	}
	if pol.MaxSessionAgeHours > 0 && !anchor.IsZero() && now.Sub(anchor) >= time.Duration(pol.MaxSessionAgeHours)*time.Hour {
		return RotationAdvice{ShouldRotate: true, Reason: "max_session_age_exceeded", Policy: pol}
	}
	return RotationAdvice{ShouldRotate: false, Reason: "within_budget", Policy: pol}
}

// CommentBlock represents one task comment considered for sha256 delta skipping.
type CommentBlock struct {
	ID   string `json:"id"`
	Body string `json:"body"`
}

// ContextDeltaResult is the output of ComputeContextDelta.
type ContextDeltaResult struct {
	IncludeDescription bool           `json:"include_description"`
	DeltaDescription   string         `json:"delta_description,omitempty"`
	DeltaComments      []CommentBlock `json:"delta_comments"`
	NextHashes         ContextHashes  `json:"next_hashes"`
	OmittedBlocks      int            `json:"omitted_blocks"`
	SavedChars         int            `json:"saved_chars"`
}

func sha256Trimmed(s string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(s)))
	return hex.EncodeToString(sum[:])
}

// ComputeContextDelta implements PaperClip's Task Context Ownership contract:
// unchanged description and already-delivered comments (matching sha256) are
// omitted on resume while edited or newly added comments are preserved.
func ComputeContextDelta(prev ContextHashes, description string, comments []CommentBlock) ContextDeltaResult {
	descTrim := strings.TrimSpace(description)
	descHash := ""
	if descTrim != "" {
		descHash = sha256Trimmed(descTrim)
	}
	nextHashes := ContextHashes{
		DescriptionSHA256: descHash,
		CommentHashes:     make(map[string]string, len(comments)),
	}

	omitted := 0
	savedChars := 0
	includeDesc := false
	deltaDesc := ""
	if descTrim != "" {
		if prev.DescriptionSHA256 != "" && prev.DescriptionSHA256 == descHash {
			omitted++
			savedChars += len(descTrim)
		} else {
			includeDesc = true
			deltaDesc = descTrim
		}
	}

	deltaComments := make([]CommentBlock, 0, len(comments))
	for _, c := range comments {
		bodyTrim := strings.TrimSpace(c.Body)
		h := sha256Trimmed(bodyTrim)
		nextHashes.CommentHashes[c.ID] = h
		if prev.CommentHashes != nil && prev.CommentHashes[c.ID] == h {
			omitted++
			savedChars += len(bodyTrim)
			continue
		}
		deltaComments = append(deltaComments, CommentBlock{ID: c.ID, Body: bodyTrim})
	}

	return ContextDeltaResult{
		IncludeDescription: includeDesc,
		DeltaDescription:   deltaDesc,
		DeltaComments:      deltaComments,
		NextHashes:         nextHashes,
		OmittedBlocks:      omitted,
		SavedChars:         savedChars,
	}
}

// SessionStore persists agent_task_sessions (0057).
type SessionStore interface {
	ListSessions(ctx context.Context, workspaceID string) ([]AgentTaskSession, error)
	GetSession(ctx context.Context, workspaceID, id string) (AgentTaskSession, error)
	UpsertSession(ctx context.Context, s AgentTaskSession) (AgentTaskSession, error)
	RotateSession(ctx context.Context, workspaceID, id string) (AgentTaskSession, error)
}

func cloneContextHashes(in ContextHashes) ContextHashes {
	out := ContextHashes{DescriptionSHA256: in.DescriptionSHA256}
	if len(in.CommentHashes) > 0 {
		out.CommentHashes = make(map[string]string, len(in.CommentHashes))
		for k, v := range in.CommentHashes {
			out.CommentHashes[k] = v
		}
	}
	return out
}

func cloneSession(s AgentTaskSession) AgentTaskSession {
	s.ContextHashes = cloneContextHashes(s.ContextHashes)
	if s.RotatedAt != nil {
		t := *s.RotatedAt
		s.RotatedAt = &t
	}
	return s
}

type MemorySessionStore struct {
	mu       sync.RWMutex
	sessions map[string]AgentTaskSession // id -> session
	byKey    map[string]string           // ws|agent|adapter|task -> id
}

func NewMemorySessionStore() *MemorySessionStore {
	return &MemorySessionStore{
		sessions: map[string]AgentTaskSession{},
		byKey:    map[string]string{},
	}
}

func (s *MemorySessionStore) ListSessions(_ context.Context, workspaceID string) ([]AgentTaskSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	now := time.Now().UTC()
	out := make([]AgentTaskSession, 0)
	for _, sess := range s.sessions {
		if sess.WorkspaceID == workspaceID {
			c := cloneSession(sess)
			c.RotationAdvice = EvaluateSessionRotation(c, now)
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out, nil
}

func (s *MemorySessionStore) GetSession(_ context.Context, workspaceID, id string) (AgentTaskSession, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	sess, ok := s.sessions[id]
	if !ok || sess.WorkspaceID != workspaceID {
		return AgentTaskSession{}, ErrNotFound
	}
	c := cloneSession(sess)
	c.RotationAdvice = EvaluateSessionRotation(c, time.Now().UTC())
	return c, nil
}

func (s *MemorySessionStore) UpsertSession(_ context.Context, in AgentTaskSession) (AgentTaskSession, error) {
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.AgentID = strings.TrimSpace(in.AgentID)
	in.AdapterType = strings.TrimSpace(in.AdapterType)
	in.TaskKey = strings.TrimSpace(in.TaskKey)
	if in.WorkspaceID == "" || in.AgentID == "" || in.AdapterType == "" || in.TaskKey == "" {
		return AgentTaskSession{}, fmt.Errorf("%w: workspace_id, agent_id, adapter_type, task_key required", ErrInvalidInput)
	}
	if in.RunCount < 0 || in.CumulativeInputTokens < 0 {
		return AgentTaskSession{}, fmt.Errorf("%w: counters must be non-negative", ErrInvalidInput)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	key := in.WorkspaceID + "|" + in.AgentID + "|" + in.AdapterType + "|" + in.TaskKey
	if existingID, ok := s.byKey[key]; ok {
		cur := s.sessions[existingID]
		if strings.TrimSpace(in.SessionDisplayID) != "" {
			cur.SessionDisplayID = strings.TrimSpace(in.SessionDisplayID)
		}
		if strings.TrimSpace(in.LastRunID) != "" {
			cur.LastRunID = strings.TrimSpace(in.LastRunID)
		}
		cur.RunCount += in.RunCount
		cur.CumulativeInputTokens += in.CumulativeInputTokens
		if in.ContextHashes.DescriptionSHA256 != "" || len(in.ContextHashes.CommentHashes) > 0 {
			cur.ContextHashes = cloneContextHashes(in.ContextHashes)
		}
		cur.UpdatedAt = now
		cur.RotationAdvice = EvaluateSessionRotation(cur, now)
		s.sessions[existingID] = cur
		return cloneSession(cur), nil
	}
	// P0-1: Always generate ID server-side.
	in.ID = newID("ats")
	in.ContextHashes = cloneContextHashes(in.ContextHashes)
	in.CreatedAt = now
	in.UpdatedAt = now
	in.RotationAdvice = EvaluateSessionRotation(in, now)
	s.sessions[in.ID] = in
	s.byKey[key] = in.ID
	return cloneSession(in), nil
}

func (s *MemorySessionStore) RotateSession(_ context.Context, workspaceID, id string) (AgentTaskSession, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cur, ok := s.sessions[id]
	if !ok || cur.WorkspaceID != workspaceID {
		return AgentTaskSession{}, ErrNotFound
	}
	now := time.Now().UTC()
	cur.RunCount = 0
	cur.CumulativeInputTokens = 0
	cur.ContextHashes = ContextHashes{}
	cur.RotatedAt = &now
	cur.UpdatedAt = now
	cur.RotationAdvice = EvaluateSessionRotation(cur, now)
	s.sessions[id] = cur
	return cur, nil
}

type PostgresSessionStore struct {
	pool *pgxpool.Pool
}

func NewPostgresSessionStore(pool *pgxpool.Pool) *PostgresSessionStore {
	return &PostgresSessionStore{pool: pool}
}

func (s *PostgresSessionStore) ListSessions(ctx context.Context, workspaceID string) ([]AgentTaskSession, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, workspace_id, agent_id, adapter_type, task_key, session_display_id, last_run_id,
		       run_count, cumulative_input_tokens, context_hashes, rotated_at, created_at, updated_at
		FROM agent_task_sessions
		WHERE workspace_id = $1
		ORDER BY updated_at DESC
	`, workspaceID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now().UTC()
	out := make([]AgentTaskSession, 0)
	for rows.Next() {
		var sess AgentTaskSession
		var rawHashes []byte
		if err := rows.Scan(&sess.ID, &sess.WorkspaceID, &sess.AgentID, &sess.AdapterType, &sess.TaskKey,
			&sess.SessionDisplayID, &sess.LastRunID, &sess.RunCount, &sess.CumulativeInputTokens,
			&rawHashes, &sess.RotatedAt, &sess.CreatedAt, &sess.UpdatedAt); err != nil {
			return nil, err
		}
		if len(rawHashes) > 0 {
			_ = json.Unmarshal(rawHashes, &sess.ContextHashes)
		}
		sess.RotationAdvice = EvaluateSessionRotation(sess, now)
		out = append(out, sess)
	}
	return out, rows.Err()
}

func (s *PostgresSessionStore) GetSession(ctx context.Context, workspaceID, id string) (AgentTaskSession, error) {
	var sess AgentTaskSession
	var rawHashes []byte
	err := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, agent_id, adapter_type, task_key, session_display_id, last_run_id,
		       run_count, cumulative_input_tokens, context_hashes, rotated_at, created_at, updated_at
		FROM agent_task_sessions
		WHERE workspace_id = $1 AND id = $2
	`, workspaceID, id).Scan(
		&sess.ID, &sess.WorkspaceID, &sess.AgentID, &sess.AdapterType, &sess.TaskKey,
		&sess.SessionDisplayID, &sess.LastRunID, &sess.RunCount, &sess.CumulativeInputTokens,
		&rawHashes, &sess.RotatedAt, &sess.CreatedAt, &sess.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTaskSession{}, ErrNotFound
	}
	if err != nil {
		return AgentTaskSession{}, err
	}
	if len(rawHashes) > 0 {
		_ = json.Unmarshal(rawHashes, &sess.ContextHashes)
	}
	sess.RotationAdvice = EvaluateSessionRotation(sess, time.Now().UTC())
	return sess, nil
}

func (s *PostgresSessionStore) UpsertSession(ctx context.Context, in AgentTaskSession) (AgentTaskSession, error) {
	in.WorkspaceID = strings.TrimSpace(in.WorkspaceID)
	in.AgentID = strings.TrimSpace(in.AgentID)
	in.AdapterType = strings.TrimSpace(in.AdapterType)
	in.TaskKey = strings.TrimSpace(in.TaskKey)
	if in.WorkspaceID == "" || in.AgentID == "" || in.AdapterType == "" || in.TaskKey == "" {
		return AgentTaskSession{}, fmt.Errorf("%w: workspace_id, agent_id, adapter_type, task_key required", ErrInvalidInput)
	}
	if in.RunCount < 0 || in.CumulativeInputTokens < 0 {
		return AgentTaskSession{}, fmt.Errorf("%w: counters must be non-negative", ErrInvalidInput)
	}
	// P0-1: Always generate ID server-side.
	in.ID = newID("ats")
	hashBytes, _ := json.Marshal(in.ContextHashes)
	var saved AgentTaskSession
	var rawHashes []byte
	err := s.pool.QueryRow(ctx, `
		INSERT INTO agent_task_sessions (id, workspace_id, agent_id, adapter_type, task_key, session_display_id, last_run_id, run_count, cumulative_input_tokens, context_hashes)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)
		ON CONFLICT (workspace_id, agent_id, adapter_type, task_key)
		DO UPDATE SET session_display_id = CASE WHEN EXCLUDED.session_display_id <> '' THEN EXCLUDED.session_display_id ELSE agent_task_sessions.session_display_id END,
		              last_run_id = CASE WHEN EXCLUDED.last_run_id <> '' THEN EXCLUDED.last_run_id ELSE agent_task_sessions.last_run_id END,
		              run_count = agent_task_sessions.run_count + EXCLUDED.run_count,
		              cumulative_input_tokens = agent_task_sessions.cumulative_input_tokens + EXCLUDED.cumulative_input_tokens,
		              context_hashes = CASE WHEN EXCLUDED.context_hashes <> '{}'::jsonb THEN EXCLUDED.context_hashes ELSE agent_task_sessions.context_hashes END,
		              updated_at = NOW()
		RETURNING id, workspace_id, agent_id, adapter_type, task_key, session_display_id, last_run_id,
		          run_count, cumulative_input_tokens, context_hashes, rotated_at, created_at, updated_at
	`, in.ID, in.WorkspaceID, in.AgentID, in.AdapterType, in.TaskKey, in.SessionDisplayID, in.LastRunID,
		in.RunCount, in.CumulativeInputTokens, hashBytes).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.AgentID, &saved.AdapterType, &saved.TaskKey,
		&saved.SessionDisplayID, &saved.LastRunID, &saved.RunCount, &saved.CumulativeInputTokens,
		&rawHashes, &saved.RotatedAt, &saved.CreatedAt, &saved.UpdatedAt,
	)
	if err != nil {
		return AgentTaskSession{}, err
	}
	if len(rawHashes) > 0 {
		_ = json.Unmarshal(rawHashes, &saved.ContextHashes)
	}
	saved.RotationAdvice = EvaluateSessionRotation(saved, time.Now().UTC())
	return saved, nil
}

func (s *PostgresSessionStore) RotateSession(ctx context.Context, workspaceID, id string) (AgentTaskSession, error) {
	var saved AgentTaskSession
	var rawHashes []byte
	err := s.pool.QueryRow(ctx, `
		UPDATE agent_task_sessions
		SET run_count = 0, cumulative_input_tokens = 0, context_hashes = '{}'::jsonb,
		    rotated_at = NOW(), updated_at = NOW()
		WHERE workspace_id = $1 AND id = $2
		RETURNING id, workspace_id, agent_id, adapter_type, task_key, session_display_id, last_run_id,
		          run_count, cumulative_input_tokens, context_hashes, rotated_at, created_at, updated_at
	`, workspaceID, id).Scan(
		&saved.ID, &saved.WorkspaceID, &saved.AgentID, &saved.AdapterType, &saved.TaskKey,
		&saved.SessionDisplayID, &saved.LastRunID, &saved.RunCount, &saved.CumulativeInputTokens,
		&rawHashes, &saved.RotatedAt, &saved.CreatedAt, &saved.UpdatedAt,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		return AgentTaskSession{}, ErrNotFound
	}
	if err != nil {
		return AgentTaskSession{}, err
	}
	saved.RotationAdvice = EvaluateSessionRotation(saved, time.Now().UTC())
	return saved, nil
}
