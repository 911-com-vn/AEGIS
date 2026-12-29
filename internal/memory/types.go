// Package memory implements AEGIS's 4-tier Factory & Agent Memory Control Plane
// combining PaperClip's control-plane bindings/provenance/session compaction,
// Orca's bounded Markdown persona discipline, and OpenBot's LRU curation.
package memory

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"strings"
	"time"
)

const (
	ScopeWorkspace = "workspace"
	ScopeFactory   = "factory"
	ScopeAgent     = "agent"

	KindFact     = "fact"
	KindRule     = "rule"
	KindLesson   = "lesson"
	KindPlaybook = "playbook" // old entries only; new playbooks are pages (internal/playbook)
	KindDecision = "decision"

	ProviderPostgresBuiltin = "postgres_builtin"
	ProviderLocalMarkdown   = "local_markdown"
	ProviderMCPMem0         = "mcp_mem0"
	ProviderMCPCognee       = "mcp_cognee"
	ProviderMCPZep          = "mcp_zep"
)

var (
	ErrNotFound        = errors.New("memory: not found")
	ErrInvalidInput    = errors.New("memory: invalid input")
	ErrLockedImmutable = errors.New("memory: locked entry cannot be modified by agent")
)

type Provenance struct {
	WorkItemID string `json:"work_item_id,omitempty"`
	RunID      string `json:"run_id,omitempty"`
	Stage      string `json:"stage,omitempty"`
	ActorID    string `json:"actor_id,omitempty"`
}

type MemoryEntry struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	ScopeKind   string     `json:"scope_kind"` // workspace | factory | agent
	ScopeID     string     `json:"scope_id"`
	TeamID      string     `json:"team_id,omitempty"`
	Kind        string     `json:"kind"` // fact | rule | lesson | playbook | decision
	Title       string     `json:"title"`
	Content     string     `json:"content"`
	Locked      bool       `json:"locked"`
	UserSaved   bool       `json:"user_saved"`
	Archived    bool       `json:"archived"`
	Provenance  Provenance `json:"provenance"`
	UseCount    int        `json:"use_count"`
	LastUsedAt  time.Time  `json:"last_used_at"`
	CreatedBy   string     `json:"created_by,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	UpdatedAt   time.Time  `json:"updated_at"`
}

type MemoryBinding struct {
	ID          string         `json:"id"`
	WorkspaceID string         `json:"workspace_id"`
	TargetKind  string         `json:"target_kind"` // workspace | factory | agent
	TargetID    string         `json:"target_id"`
	ProviderKey string         `json:"provider_key"`
	Config      map[string]any `json:"config"`
	AutoHydrate bool           `json:"auto_hydrate"`
	AutoCapture bool           `json:"auto_capture"`
	UpdatedBy   string         `json:"updated_by,omitempty"`
	UpdatedAt   time.Time      `json:"updated_at"`
}

type ListFilter struct {
	WorkspaceID     string
	ScopeKind       string
	ScopeID         string
	Query           string
	IncludeArchived bool
	Limit           int
}

type PatchEntryInput struct {
	Title    *string `json:"title,omitempty"`
	Content  *string `json:"content,omitempty"`
	Locked   *bool   `json:"locked,omitempty"`
	Archived *bool   `json:"archived,omitempty"`
}

type HydrateRequest struct {
	WorkspaceID string `json:"workspace_id"`
	FactoryID   string `json:"factory_id,omitempty"`
	AgentID     string `json:"agent_id,omitempty"`
	WorkItemID  string `json:"work_item_id,omitempty"`
	BlindReview bool   `json:"blind_review,omitempty"`
	MaxTokens   int    `json:"max_tokens,omitempty"`
}

type HydrateResult struct {
	Binding         MemoryBinding `json:"binding"`
	IncludedEntries []MemoryEntry `json:"included_entries"`
	PromptBlock     string        `json:"prompt_block"`
	EstimatedTokens int           `json:"estimated_tokens"`
	OmittedCount    int           `json:"omitted_count"`
}

type CurationResult struct {
	KeptCount     int      `json:"kept_count"`
	ArchivedCount int      `json:"archived_count"`
	ArchivedIDs   []string `json:"archived_ids"`
}

func newID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func ValidScopeKind(s string) bool {
	switch strings.TrimSpace(s) {
	case ScopeWorkspace, ScopeFactory, ScopeAgent:
		return true
	default:
		return false
	}
}

func ValidEntryKind(k string) bool {
	switch strings.TrimSpace(k) {
	case KindFact, KindRule, KindLesson, KindPlaybook, KindDecision:
		return true
	default:
		return false
	}
}

func ValidProviderKey(p string) bool {
	switch strings.TrimSpace(p) {
	case ProviderPostgresBuiltin, ProviderLocalMarkdown, ProviderMCPMem0, ProviderMCPCognee, ProviderMCPZep:
		return true
	default:
		return false
	}
}

func estimateTokens(text string) int {
	n := len(strings.TrimSpace(text))
	if n == 0 {
		return 0
	}
	return (n + 3) / 4
}
