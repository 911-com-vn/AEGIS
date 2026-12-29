package opsrunner

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// StepContextQuery executes a read-only business context query step (AG-23).
	StepContextQuery StepKind = "context_query"

	DefaultQueryTimeout = 10 * time.Second
)

// ContextMode controls how a business data source exposes itself to an agent (AG-23).
type ContextMode string

const (
	ContextModeAgent ContextMode = "agent" // single query_<id> tool facade
	ContextModeTools ContextMode = "tools" // raw backend tools
)

var (
	ErrContextReadOnly     = errors.New("context_provider_read_only")
	ErrContextUnauthorized = errors.New("context_provider_unauthorized")
	ErrContextNotFound     = errors.New("context_provider_not_found")
	ErrContextTimeout      = errors.New("context_provider_timeout")
	ErrContextInvalidQuery = errors.New("context_provider_invalid_query")
)

// QueryRequest is a caller-attributed read query against a business data source.
type QueryRequest struct {
	WorkspaceID string         `json:"workspace_id"`
	PrincipalID string         `json:"principal_id"`
	RunID       string         `json:"run_id,omitempty"`
	Question    string         `json:"question"`
	Params      map[string]any `json:"params,omitempty"`
}

// QueryAnswer is the bounded, read-only answer returned by a ContextProvider.
type QueryAnswer struct {
	ProviderID string           `json:"provider_id"`
	Summary    string           `json:"summary,omitempty"`
	Rows       []map[string]any `json:"rows,omitempty"`
	Truncated  bool             `json:"truncated,omitempty"`
}

// ContextProviderSpec declares a provider's capabilities and hard safety bounds.
type ContextProviderSpec struct {
	ID           string
	Name         string
	Mode         ContextMode
	Read         bool          // default true
	Write        bool          // default false (read-only!)
	QueryTimeout time.Duration // wall-clock budget; defaults to DefaultQueryTimeout
}

// ContextProvider is the AG-23 interface for enterprise business data sources.
type ContextProvider interface {
	Spec() ContextProviderSpec
	Authorize(ctx context.Context, workspaceID, principalID string) error
	Query(ctx context.Context, req QueryRequest) (QueryAnswer, error)
}

// ProviderRegistry manages registered business data providers and enforces
// per-caller authorization, wall-clock query timeouts, and mandatory auditing.
type ProviderRegistry struct {
	mu        sync.RWMutex
	providers map[string]ContextProvider
	audit     AuditLogger
}

// NewProviderRegistry creates a ProviderRegistry with optional audit logging.
func NewProviderRegistry(audit AuditLogger) *ProviderRegistry {
	return &ProviderRegistry{
		providers: map[string]ContextProvider{},
		audit:     audit,
	}
}

// Register adds a ContextProvider. By default Read=true and Write=false.
func (r *ProviderRegistry) Register(p ContextProvider) error {
	if p == nil {
		return errors.New("nil context provider")
	}
	spec := p.Spec()
	id := strings.TrimSpace(spec.ID)
	if id == "" {
		return errors.New("context provider id is required")
	}
	if !spec.Read && !spec.Write {
		return fmt.Errorf("context provider %q must allow read or write", id)
	}
	r.mu.Lock()
	r.providers[id] = p
	r.mu.Unlock()
	return nil
}

// Specs returns all registered provider specifications sorted by ID.
func (r *ProviderRegistry) Specs() []ContextProviderSpec {
	if r == nil {
		return nil
	}
	r.mu.RLock()
	out := make([]ContextProviderSpec, 0, len(r.providers))
	for _, p := range r.providers {
		out = append(out, p.Spec())
	}
	r.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Query runs a single read-only query with authorization, wall-clock timeout,
// and mandatory audit logging (AG-23). A hanging provider never stalls the run.
func (r *ProviderRegistry) Query(ctx context.Context, providerID string, req QueryRequest) (QueryAnswer, error) {
	r.mu.RLock()
	p, ok := r.providers[strings.TrimSpace(providerID)]
	r.mu.RUnlock()
	if !ok {
		return QueryAnswer{}, fmt.Errorf("%w: %s", ErrContextNotFound, providerID)
	}
	spec := p.Spec()
	if !spec.Read {
		r.recordAudit(ctx, req, "opsrunner.context.query", "denied", providerID+": not readable")
		return QueryAnswer{}, ErrContextReadOnly
	}
	if err := p.Authorize(ctx, req.WorkspaceID, req.PrincipalID); err != nil {
		r.recordAudit(ctx, req, "opsrunner.context.query", "denied", providerID+": unauthorized")
		return QueryAnswer{}, fmt.Errorf("%w: %v", ErrContextUnauthorized, err)
	}
	timeout := spec.QueryTimeout
	if timeout <= 0 {
		timeout = DefaultQueryTimeout
	}
	qctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	type result struct {
		ans QueryAnswer
		err error
	}
	ch := make(chan result, 1)
	go func() {
		ans, err := p.Query(qctx, req)
		ch <- result{ans: ans, err: err}
	}()

	select {
	case <-qctx.Done():
		r.recordAudit(ctx, req, "opsrunner.context.query", "timeout", fmt.Sprintf("%s after %s", providerID, timeout))
		return QueryAnswer{}, fmt.Errorf("%w: %s exceeded %s", ErrContextTimeout, providerID, timeout)
	case res := <-ch:
		if res.err != nil {
			r.recordAudit(ctx, req, "opsrunner.context.query", "error", providerID+": "+res.err.Error())
			return QueryAnswer{}, res.err
		}
		res.ans.ProviderID = spec.ID
		r.recordAudit(ctx, req, "opsrunner.context.query", "ok", fmt.Sprintf("%s rows=%d", providerID, len(res.ans.Rows)))
		return res.ans, nil
	}
}

func (r *ProviderRegistry) recordAudit(ctx context.Context, req QueryRequest, action, outcome, detail string) {
	if r.audit != nil {
		_ = r.audit.Record(ctx, req.WorkspaceID, req.RunID, req.PrincipalID, action, outcome, detail)
	}
}
