package router

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// PGCommentsAndChatStore persists artifact passage comments and standing Agent
// Chat threads/messages in PostgreSQL (migration 0047).
type PGCommentsAndChatStore struct {
	pool *pgxpool.Pool
}

// NewPGCommentsAndChatStore creates a PostgreSQL-backed CollabStore.
func NewPGCommentsAndChatStore(pool *pgxpool.Pool) *PGCommentsAndChatStore {
	return &PGCommentsAndChatStore{pool: pool}
}

func (s *PGCommentsAndChatStore) AddComment(c ArtifactComment) ArtifactComment {
	if c.ID == "" {
		c.ID = newCollabID("acmt")
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	var wiID, resolvedBy any
	if c.WorkItemID != "" {
		wiID = c.WorkItemID
	}
	if c.ResolvedBy != "" {
		resolvedBy = c.ResolvedBy
	}
	var startPtr, endPtr any
	if c.AnchorStart != 0 {
		startPtr = c.AnchorStart
	}
	if c.AnchorEnd != 0 {
		endPtr = c.AnchorEnd
	}
	_, err := s.pool.Exec(context.Background(), `
		INSERT INTO artifact_comments (
			id, workspace_id, artifact_id, work_item_id, anchor_quote,
			anchor_start, anchor_end, body, author_id, author_kind,
			resolved, resolved_by, created_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13)`,
		c.ID, c.WorkspaceID, c.ArtifactID, wiID, c.AnchorQuote,
		startPtr, endPtr, c.Body, c.AuthorID, c.AuthorKind,
		c.Resolved, resolvedBy, c.CreatedAt)
	if err != nil {
		log.Printf("collab/pg: insert artifact_comment %s: %v", c.ID, err)
	}
	return c
}

func (s *PGCommentsAndChatStore) ListArtifactComments(artifactID string) []ArtifactComment {
	rows, err := s.pool.Query(context.Background(), `
		SELECT id, workspace_id, artifact_id, COALESCE(work_item_id,''), anchor_quote,
		       COALESCE(anchor_start,0), COALESCE(anchor_end,0), body, author_id, author_kind,
		       resolved, COALESCE(resolved_by,''), created_at
		FROM artifact_comments
		WHERE artifact_id = $1
		ORDER BY created_at ASC`, artifactID)
	if err != nil {
		log.Printf("collab/pg: list artifact_comments %s: %v", artifactID, err)
		return nil
	}
	defer rows.Close()
	out := make([]ArtifactComment, 0)
	for rows.Next() {
		var c ArtifactComment
		if err := rows.Scan(&c.ID, &c.WorkspaceID, &c.ArtifactID, &c.WorkItemID, &c.AnchorQuote,
			&c.AnchorStart, &c.AnchorEnd, &c.Body, &c.AuthorID, &c.AuthorKind,
			&c.Resolved, &c.ResolvedBy, &c.CreatedAt); err != nil {
			log.Printf("collab/pg: scan artifact_comment: %v", err)
			return out
		}
		out = append(out, c)
	}
	return out
}

func (s *PGCommentsAndChatStore) SetCommentResolvedIf(artifactID, commentID string, resolved bool, actorID string, allow func(workspaceID string) bool) (ArtifactComment, bool) {
	ctx := context.Background()
	var c ArtifactComment
	err := s.pool.QueryRow(ctx, `
		SELECT id, workspace_id, artifact_id, COALESCE(work_item_id,''), anchor_quote,
		       COALESCE(anchor_start,0), COALESCE(anchor_end,0), body, author_id, author_kind,
		       resolved, COALESCE(resolved_by,''), created_at
		FROM artifact_comments
		WHERE id = $1 AND artifact_id = $2`, commentID, artifactID).
		Scan(&c.ID, &c.WorkspaceID, &c.ArtifactID, &c.WorkItemID, &c.AnchorQuote,
			&c.AnchorStart, &c.AnchorEnd, &c.Body, &c.AuthorID, &c.AuthorKind,
			&c.Resolved, &c.ResolvedBy, &c.CreatedAt)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("collab/pg: get artifact_comment %s: %v", commentID, err)
		}
		return ArtifactComment{}, false
	}
	if allow != nil && !allow(c.WorkspaceID) {
		return ArtifactComment{}, false
	}
	var resBy any
	c.Resolved = resolved
	if resolved {
		c.ResolvedBy = actorID
		resBy = actorID
	} else {
		c.ResolvedBy = ""
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE artifact_comments SET resolved = $1, resolved_by = $2
		WHERE id = $3 AND artifact_id = $4 AND workspace_id = $5`,
		resolved, resBy, commentID, artifactID, c.WorkspaceID); err != nil {
		log.Printf("collab/pg: update artifact_comment %s: %v", commentID, err)
		return ArtifactComment{}, false
	}
	return c, true
}

func (s *PGCommentsAndChatStore) CreateThread(t AgentChatThread) AgentChatThread {
	if t.ID == "" {
		t.ID = newCollabID("chat")
	}
	if t.WorkerName == "" {
		t.WorkerName = "foreman"
	}
	if t.Status == "" {
		t.Status = "open"
	}
	now := time.Now().UTC()
	t.CreatedAt = now
	t.UpdatedAt = now
	var linked any
	if t.LinkedWorkItemID != "" {
		linked = t.LinkedWorkItemID
	}
	if _, err := s.pool.Exec(context.Background(), `
		INSERT INTO agent_chat_threads (
			id, workspace_id, factory_id, worker_name, title,
			created_by, linked_work_item_id, status, created_at, updated_at
		) VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10)`,
		t.ID, t.WorkspaceID, t.FactoryID, t.WorkerName, t.Title,
		t.CreatedBy, linked, t.Status, t.CreatedAt, t.UpdatedAt); err != nil {
		log.Printf("collab/pg: insert agent_chat_thread %s: %v", t.ID, err)
	}
	return t
}

func (s *PGCommentsAndChatStore) ListThreads(factoryID string) []AgentChatThread {
	rows, err := s.pool.Query(context.Background(), `
		SELECT id, workspace_id, factory_id, worker_name, title, created_by,
		       COALESCE(linked_work_item_id,''), status, created_at, updated_at
		FROM agent_chat_threads
		WHERE factory_id = $1
		ORDER BY updated_at DESC`, factoryID)
	if err != nil {
		log.Printf("collab/pg: list agent_chat_threads %s: %v", factoryID, err)
		return nil
	}
	defer rows.Close()
	out := make([]AgentChatThread, 0)
	for rows.Next() {
		var t AgentChatThread
		if err := rows.Scan(&t.ID, &t.WorkspaceID, &t.FactoryID, &t.WorkerName, &t.Title,
			&t.CreatedBy, &t.LinkedWorkItemID, &t.Status, &t.CreatedAt, &t.UpdatedAt); err != nil {
			log.Printf("collab/pg: scan agent_chat_thread: %v", err)
			return out
		}
		out = append(out, t)
	}
	return out
}

func (s *PGCommentsAndChatStore) GetThread(id string) (AgentChatThread, bool) {
	var t AgentChatThread
	err := s.pool.QueryRow(context.Background(), `
		SELECT id, workspace_id, factory_id, worker_name, title, created_by,
		       COALESCE(linked_work_item_id,''), status, created_at, updated_at
		FROM agent_chat_threads
		WHERE id = $1`, id).
		Scan(&t.ID, &t.WorkspaceID, &t.FactoryID, &t.WorkerName, &t.Title,
			&t.CreatedBy, &t.LinkedWorkItemID, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("collab/pg: get agent_chat_thread %s: %v", id, err)
		}
		return AgentChatThread{}, false
	}
	return t, true
}

func (s *PGCommentsAndChatStore) AppendMessage(m AgentChatMessage) (AgentChatMessage, bool) {
	ctx := context.Background()
	if m.ID == "" {
		m.ID = newCollabID("cmsg")
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	var runID any
	if m.RunID != "" {
		runID = m.RunID
	}
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		log.Printf("collab/pg: begin append message: %v", err)
		return AgentChatMessage{}, false
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `
		INSERT INTO agent_chat_messages (id, thread_id, author_id, author_kind, body, run_id, created_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`,
		m.ID, m.ThreadID, m.AuthorID, m.AuthorKind, m.Body, runID, m.CreatedAt); err != nil {
		log.Printf("collab/pg: insert agent_chat_message %s: %v", m.ID, err)
		return AgentChatMessage{}, false
	}
	if _, err := tx.Exec(ctx, `UPDATE agent_chat_threads SET updated_at = $1 WHERE id = $2`, m.CreatedAt, m.ThreadID); err != nil {
		log.Printf("collab/pg: touch agent_chat_thread %s: %v", m.ThreadID, err)
		return AgentChatMessage{}, false
	}
	if err := tx.Commit(ctx); err != nil {
		log.Printf("collab/pg: commit append message: %v", err)
		return AgentChatMessage{}, false
	}
	return m, true
}

func (s *PGCommentsAndChatStore) ListMessages(threadID string) []AgentChatMessage {
	rows, err := s.pool.Query(context.Background(), `
		SELECT id, thread_id, author_id, author_kind, body, COALESCE(run_id,''), created_at
		FROM agent_chat_messages
		WHERE thread_id = $1
		ORDER BY created_at ASC, id ASC`, threadID)
	if err != nil {
		log.Printf("collab/pg: list agent_chat_messages %s: %v", threadID, err)
		return nil
	}
	defer rows.Close()
	out := make([]AgentChatMessage, 0)
	for rows.Next() {
		var m AgentChatMessage
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.AuthorID, &m.AuthorKind, &m.Body, &m.RunID, &m.CreatedAt); err != nil {
			log.Printf("collab/pg: scan agent_chat_message: %v", err)
			return out
		}
		out = append(out, m)
	}
	return out
}

func (s *PGCommentsAndChatStore) LinkWorkItem(threadID, workItemID string) (AgentChatThread, bool) {
	now := time.Now().UTC()
	var t AgentChatThread
	err := s.pool.QueryRow(context.Background(), `
		UPDATE agent_chat_threads
		SET linked_work_item_id = $1, status = 'handed_off', updated_at = $2
		WHERE id = $3
		RETURNING id, workspace_id, factory_id, worker_name, title, created_by,
		          COALESCE(linked_work_item_id,''), status, created_at, updated_at`,
		workItemID, now, threadID).
		Scan(&t.ID, &t.WorkspaceID, &t.FactoryID, &t.WorkerName, &t.Title,
			&t.CreatedBy, &t.LinkedWorkItemID, &t.Status, &t.CreatedAt, &t.UpdatedAt)
	if err != nil {
		log.Printf("collab/pg: link work item %s -> %s: %v", threadID, workItemID, err)
		return AgentChatThread{}, false
	}
	return t, true
}
