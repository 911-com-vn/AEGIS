package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

type ArtifactComment struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	ArtifactID  string    `json:"artifact_id"`
	WorkItemID  string    `json:"work_item_id,omitempty"`
	AnchorQuote string    `json:"anchor_quote"`
	AnchorStart int       `json:"anchor_start,omitempty"`
	AnchorEnd   int       `json:"anchor_end,omitempty"`
	Body        string    `json:"body"`
	AuthorID    string    `json:"author_id"`
	AuthorKind  string    `json:"author_kind"`
	Resolved    bool      `json:"resolved"`
	ResolvedBy  string    `json:"resolved_by,omitempty"`
	CreatedAt   time.Time `json:"created_at"`
}

type AgentChatThread struct {
	ID               string    `json:"id"`
	WorkspaceID      string    `json:"workspace_id"`
	FactoryID        string    `json:"factory_id"`
	WorkerName       string    `json:"worker_name"`
	Title            string    `json:"title"`
	CreatedBy        string    `json:"created_by"`
	LinkedWorkItemID string    `json:"linked_work_item_id,omitempty"`
	Status           string    `json:"status"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type AgentChatMessage struct {
	ID         string    `json:"id"`
	ThreadID   string    `json:"thread_id"`
	AuthorID   string    `json:"author_id"`
	AuthorKind string    `json:"author_kind"`
	Body       string    `json:"body"`
	RunID      string    `json:"run_id,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
}

// ChatHandoffFunc creates a Factory Work Item from a standing Agent Chat thread
// and returns the newly created work_item_id.
type ChatHandoffFunc func(ctx context.Context, thread AgentChatThread, transcript string, actor auth.Principal) (string, error)

// ChatResponderFunc dispatches an agent response when a human sends a message
// in an Agent Chat thread. Return either an immediate reply text, or a runID
// when the reply will be appended asynchronously once the worker run finishes.
type ChatResponderFunc func(ctx context.Context, thread AgentChatThread, history []AgentChatMessage, latest AgentChatMessage, actor auth.Principal) (runID string, reply string, err error)

// CollabStore is implemented by both the in-memory CommentsAndChatStore and
// the PostgreSQL-backed PGCommentsAndChatStore (migration 0047).
type CollabStore interface {
	AddComment(c ArtifactComment) ArtifactComment
	ListArtifactComments(artifactID string) []ArtifactComment
	SetCommentResolvedIf(artifactID, commentID string, resolved bool, actorID string, allow func(workspaceID string) bool) (ArtifactComment, bool)
	CreateThread(t AgentChatThread) AgentChatThread
	ListThreads(factoryID string) []AgentChatThread
	GetThread(id string) (AgentChatThread, bool)
	AppendMessage(m AgentChatMessage) (AgentChatMessage, bool)
	ListMessages(threadID string) []AgentChatMessage
	LinkWorkItem(threadID, workItemID string) (AgentChatThread, bool)
}

// FormatUnresolvedAnnotationsPrompt builds the reviewer annotations section
// injected into subsequent stage/rework prompts.
func FormatUnresolvedAnnotationsPrompt(comments []ArtifactComment) string {
	var open []ArtifactComment
	for _, c := range comments {
		if !c.Resolved {
			open = append(open, c)
		}
	}
	if len(open) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## Unresolved Reviewer Annotations\n")
	for _, c := range open {
		quote := strings.TrimSpace(c.AnchorQuote)
		if len(quote) > 160 {
			quote = quote[:160] + "..."
		}
		fmt.Fprintf(&b, "- [%s] > %q\n  Comment (%s): %s\n", c.ArtifactID, quote, c.AuthorID, strings.TrimSpace(c.Body))
	}
	return b.String()
}

type CommentsAndChatStore struct {
	mu       sync.RWMutex
	comments map[string]ArtifactComment    // id -> comment
	threads  map[string]AgentChatThread    // id -> thread
	messages map[string][]AgentChatMessage // threadID -> messages
}

func NewCommentsAndChatStore() *CommentsAndChatStore {
	return &CommentsAndChatStore{
		comments: map[string]ArtifactComment{},
		threads:  map[string]AgentChatThread{},
		messages: map[string][]AgentChatMessage{},
	}
}

func newCollabID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func (s *CommentsAndChatStore) AddComment(c ArtifactComment) ArtifactComment {
	s.mu.Lock()
	defer s.mu.Unlock()
	if c.ID == "" {
		c.ID = newCollabID("acmt")
	}
	if c.CreatedAt.IsZero() {
		c.CreatedAt = time.Now().UTC()
	}
	s.comments[c.ID] = c
	return c
}

func (s *CommentsAndChatStore) ListArtifactComments(artifactID string) []ArtifactComment {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []ArtifactComment
	for _, c := range s.comments {
		if c.ArtifactID == artifactID {
			out = append(out, c)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

func (s *CommentsAndChatStore) SetCommentResolved(artifactID, commentID string, resolved bool, actorID string) (ArtifactComment, bool) {
	return s.SetCommentResolvedIf(artifactID, commentID, resolved, actorID, nil)
}

// SetCommentResolvedIf atomically authorizes workspace access before mutating
// the comment state so cross-tenant callers cannot mutate victim comments.
func (s *CommentsAndChatStore) SetCommentResolvedIf(artifactID, commentID string, resolved bool, actorID string, allow func(workspaceID string) bool) (ArtifactComment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.comments[commentID]
	if !ok || c.ArtifactID != artifactID {
		return ArtifactComment{}, false
	}
	if allow != nil && !allow(c.WorkspaceID) {
		return ArtifactComment{}, false
	}
	c.Resolved = resolved
	if resolved {
		c.ResolvedBy = actorID
	} else {
		c.ResolvedBy = ""
	}
	s.comments[commentID] = c
	return c, true
}

func (s *CommentsAndChatStore) CreateThread(t AgentChatThread) AgentChatThread {
	s.mu.Lock()
	defer s.mu.Unlock()
	if t.ID == "" {
		t.ID = newCollabID("chat")
	}
	if strings.TrimSpace(t.WorkerName) == "" {
		t.WorkerName = "foreman"
	}
	if strings.TrimSpace(t.Status) == "" {
		t.Status = "open"
	}
	now := time.Now().UTC()
	t.CreatedAt = now
	t.UpdatedAt = now
	s.threads[t.ID] = t
	return t
}

func (s *CommentsAndChatStore) ListThreads(factoryID string) []AgentChatThread {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []AgentChatThread
	for _, t := range s.threads {
		if t.FactoryID == factoryID {
			out = append(out, t)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].UpdatedAt.After(out[j].UpdatedAt) })
	return out
}

func (s *CommentsAndChatStore) GetThread(id string) (AgentChatThread, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	t, ok := s.threads[id]
	return t, ok
}

func (s *CommentsAndChatStore) AppendMessage(m AgentChatMessage) (AgentChatMessage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.threads[m.ThreadID]
	if !ok {
		return AgentChatMessage{}, false
	}
	if m.ID == "" {
		m.ID = newCollabID("cmsg")
	}
	if m.CreatedAt.IsZero() {
		m.CreatedAt = time.Now().UTC()
	}
	s.messages[m.ThreadID] = append(s.messages[m.ThreadID], m)
	t.UpdatedAt = m.CreatedAt
	s.threads[m.ThreadID] = t
	return m, true
}

func (s *CommentsAndChatStore) ListMessages(threadID string) []AgentChatMessage {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return append([]AgentChatMessage(nil), s.messages[threadID]...)
}

func (s *CommentsAndChatStore) LinkWorkItem(threadID, workItemID string) (AgentChatThread, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.threads[threadID]
	if !ok {
		return AgentChatThread{}, false
	}
	t.LinkedWorkItemID = workItemID
	t.Status = "handed_off"
	t.UpdatedAt = time.Now().UTC()
	s.threads[threadID] = t
	return t, true
}

// ArtifactWorkspaceLookup resolves an artifact's owning workspace_id so
// comments cannot bind a victim tenant's artifact ID to an attacker workspace.
type ArtifactWorkspaceLookup interface {
	ArtifactWorkspace(ctx context.Context, artifactID string) (string, bool, error)
}

// RegisterArtifactCommentsAndChatRoutes mounts inline document passage comments
// and standing Agent Chat -> Work Item handoff routes (Paperclip Wave 5).
func RegisterArtifactCommentsAndChatRoutes(
	api fiber.Router,
	store *CommentsAndChatStore,
	handoff ChatHandoffFunc,
	ledger audit.Ledger,
) {
	RegisterArtifactCommentsAndChatRoutesWithOwners(api, store, handoff, nil, nil, ledger)
}

// RegisterArtifactCommentsAndChatRoutesWithOwners mounts Wave 5 routes with
// factory and artifact ownership verification so callers cannot attach comments
// or chat threads to another tenant's resource IDs.
func RegisterArtifactCommentsAndChatRoutesWithOwners(
	api fiber.Router,
	store *CommentsAndChatStore,
	handoff ChatHandoffFunc,
	factories SkillFactoryLookup,
	artifacts ArtifactWorkspaceLookup,
	ledger audit.Ledger,
) {
	if store == nil {
		return
	}
	RegisterArtifactCommentsAndChatRoutesFull(api, store, handoff, nil, factories, artifacts, ledger)
}

// RegisterArtifactCommentsAndChatRoutesFull mounts Wave 5 routes backed by any
// CollabStore (PostgreSQL or in-memory) with optional ChatResponderFunc so
// human messages trigger live agent replies.
func RegisterArtifactCommentsAndChatRoutesFull(
	api fiber.Router,
	store CollabStore,
	handoff ChatHandoffFunc,
	responder ChatResponderFunc,
	factories SkillFactoryLookup,
	artifacts ArtifactWorkspaceLookup,
	ledger audit.Ledger,
) {
	if api == nil || store == nil {
		return
	}

	api.Get("/artifacts/:id/comments", authz.RequireScope(authz.ScopeWorkItemRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		all := store.ListArtifactComments(c.Params("id"))
		visible := make([]ArtifactComment, 0, len(all))
		for _, item := range all {
			if p.HasWorkspaceAccess(item.WorkspaceID) {
				visible = append(visible, item)
			}
		}
		return c.JSON(fiber.Map{"comments": visible})
	})

	api.Post("/artifacts/:id/comments", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			WorkItemID  string `json:"work_item_id"`
			AnchorQuote string `json:"anchor_quote"`
			AnchorStart int    `json:"anchor_start"`
			AnchorEnd   int    `json:"anchor_end"`
			Body        string `json:"body"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if strings.TrimSpace(body.WorkspaceID) == "" || strings.TrimSpace(body.AnchorQuote) == "" || strings.TrimSpace(body.Body) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "workspace_anchor_body_required"})
		}
		if !p.HasWorkspaceAccess(body.WorkspaceID) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "workspace_denied"})
		}
		if artifacts != nil {
			artWs, found, err := artifacts.ArtifactWorkspace(c.Context(), c.Params("id"))
			if err != nil || !found || artWs != strings.TrimSpace(body.WorkspaceID) || !p.HasWorkspaceAccess(artWs) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "artifact_not_found"})
			}
		}
		saved := store.AddComment(ArtifactComment{
			WorkspaceID: body.WorkspaceID,
			ArtifactID:  c.Params("id"),
			WorkItemID:  body.WorkItemID,
			AnchorQuote: body.AnchorQuote,
			AnchorStart: body.AnchorStart,
			AnchorEnd:   body.AnchorEnd,
			Body:        body.Body,
			AuthorID:    p.ID,
			AuthorKind:  string(p.Kind),
		})
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: saved.WorkspaceID,
				PrincipalID: p.ID,
				Action:      "artifact.comment.create",
				Command:     saved.ArtifactID + ":" + saved.ID,
				Outcome:     "ok",
			})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"comment": saved})
	})

	api.Patch("/artifacts/:id/comments/:commentId", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			Resolved bool `json:"resolved"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		updated, found := store.SetCommentResolvedIf(c.Params("id"), c.Params("commentId"), body.Resolved, p.ID, p.HasWorkspaceAccess)
		if !found {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "comment_not_found"})
		}
		return c.JSON(fiber.Map{"comment": updated})
	})

	api.Get("/factories/:id/chats", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		all := store.ListThreads(c.Params("id"))
		visible := make([]AgentChatThread, 0, len(all))
		for _, t := range all {
			if p.HasWorkspaceAccess(t.WorkspaceID) {
				visible = append(visible, t)
			}
		}
		return c.JSON(fiber.Map{"threads": visible})
	})

	api.Post("/factories/:id/chats", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		var body struct {
			WorkspaceID string `json:"workspace_id"`
			WorkerName  string `json:"worker_name"`
			Title       string `json:"title"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if strings.TrimSpace(body.WorkspaceID) == "" || strings.TrimSpace(body.Title) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "workspace_and_title_required"})
		}
		if !p.HasWorkspaceAccess(body.WorkspaceID) {
			return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": "workspace_denied"})
		}
		if factories != nil {
			fac, err := factories.GetFactory(c.Context(), c.Params("id"))
			if err != nil || fac.WorkspaceID != strings.TrimSpace(body.WorkspaceID) || !p.HasWorkspaceAccess(fac.WorkspaceID) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
			}
		}
		created := store.CreateThread(AgentChatThread{
			WorkspaceID: body.WorkspaceID,
			FactoryID:   c.Params("id"),
			WorkerName:  body.WorkerName,
			Title:       strings.TrimSpace(body.Title),
			CreatedBy:   p.ID,
		})
		return c.Status(http.StatusCreated).JSON(fiber.Map{"thread": created})
	})

	api.Get("/chats/:threadId/messages", authz.RequireScope(authz.ScopeWorkItemRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		t, found := store.GetThread(c.Params("threadId"))
		if !found || !p.HasWorkspaceAccess(t.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "thread_not_found"})
		}
		return c.JSON(fiber.Map{"thread": t, "messages": store.ListMessages(t.ID)})
	})

	api.Post("/chats/:threadId/messages", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		t, found := store.GetThread(c.Params("threadId"))
		if !found || !p.HasWorkspaceAccess(t.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "thread_not_found"})
		}
		var body struct {
			Body string `json:"body"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Body) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "message_body_required"})
		}
		msg, ok := store.AppendMessage(AgentChatMessage{
			ThreadID:   t.ID,
			AuthorID:   p.ID,
			AuthorKind: string(p.Kind),
			Body:       strings.TrimSpace(body.Body),
		})
		if !ok {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "message_persist_failed"})
		}
		resp := fiber.Map{"message": msg}
		if responder != nil && p.Kind == auth.KindHuman {
			history := store.ListMessages(t.ID)
			runID, replyText, err := responder(c.Context(), t, history, msg, p)
			if err != nil {
				errMsg, _ := store.AppendMessage(AgentChatMessage{
					ThreadID:   t.ID,
					AuthorID:   t.WorkerName,
					AuthorKind: "agent",
					Body:       "Không thể gửi yêu cầu tới agent: " + err.Error(),
				})
				resp["reply_message"] = errMsg
				resp["reply_error"] = err.Error()
			} else if strings.TrimSpace(replyText) != "" {
				replyMsg, _ := store.AppendMessage(AgentChatMessage{
					ThreadID:   t.ID,
					AuthorID:   t.WorkerName,
					AuthorKind: "agent",
					Body:       strings.TrimSpace(replyText),
					RunID:      runID,
				})
				resp["reply_message"] = replyMsg
			} else if runID != "" {
				resp["reply_pending"] = true
				resp["reply_run_id"] = runID
			}
		}
		return c.Status(http.StatusCreated).JSON(resp)
	})

	api.Post("/chats/:threadId/handoff", authz.RequireScope(authz.ScopeWorkItemWrite), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		t, found := store.GetThread(c.Params("threadId"))
		if !found || !p.HasWorkspaceAccess(t.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "thread_not_found"})
		}
		if handoff == nil {
			return c.Status(http.StatusNotImplemented).JSON(fiber.Map{"error": "handoff_unconfigured"})
		}
		msgs := store.ListMessages(t.ID)
		var b strings.Builder
		fmt.Fprintf(&b, "Handed off from Agent Chat thread %s (%s):\n\n", t.ID, t.Title)
		for _, m := range msgs {
			fmt.Fprintf(&b, "- [%s] %s\n", m.AuthorID, m.Body)
		}
		wiID, err := handoff(c.Context(), t, b.String(), p)
		if err != nil {
			return c.Status(http.StatusBadGateway).JSON(fiber.Map{"error": "handoff_failed", "detail": err.Error()})
		}
		updated, _ := store.LinkWorkItem(t.ID, wiID)
		if ledger != nil {
			_, _ = ledger.Append(c.Context(), audit.Event{
				OccurredAt:  time.Now().UTC(),
				WorkspaceID: t.WorkspaceID,
				PrincipalID: p.ID,
				Action:      "agent_chat.handoff",
				Command:     t.ID + "->" + wiID,
				Outcome:     "ok",
			})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"thread": updated, "work_item_id": wiID})
	})
}
