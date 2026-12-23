package integration

import (
	"context"
	"errors"
	"sort"
	"sync"
)

var ErrBindingNotFound = errors.New("webhook_binding_not_found")

// WebhookBinding binds a webhook URL (/api/v1/webhooks/:source/:connection_id)
// to a specific workspace/factory and secret so two workspaces monitoring the
// same repo never collide or leak existence (F19-F4).
type WebhookBinding struct {
	ConnectionID string `json:"connection_id"`
	WorkspaceID  string `json:"workspace_id"`
	FactoryID    string `json:"factory_id,omitempty"`
	Source       string `json:"source"`
	SecretName   string `json:"secret_name,omitempty"`
	Secret       []byte `json:"-"`
	Repo         string `json:"repo,omitempty"`
	Enabled      bool   `json:"enabled"`
}

// WebhookBindingStore resolves per-connection webhook bindings.
type WebhookBindingStore interface {
	GetByConnection(ctx context.Context, connectionID string) (WebhookBinding, error)
	ListBySource(ctx context.Context, source string) ([]WebhookBinding, error)
}

// MemoryWebhookBindingStore is a thread-safe in-memory WebhookBindingStore.
type MemoryWebhookBindingStore struct {
	mu       sync.RWMutex
	bindings map[string]WebhookBinding
}

func NewMemoryWebhookBindingStore() *MemoryWebhookBindingStore {
	return &MemoryWebhookBindingStore{bindings: map[string]WebhookBinding{}}
}

func (s *MemoryWebhookBindingStore) Put(b WebhookBinding) {
	if s == nil || b.ConnectionID == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.bindings == nil {
		s.bindings = map[string]WebhookBinding{}
	}
	cp := b
	if len(b.Secret) > 0 {
		cp.Secret = append([]byte(nil), b.Secret...)
	}
	s.bindings[b.ConnectionID] = cp
}

func (s *MemoryWebhookBindingStore) GetByConnection(_ context.Context, connectionID string) (WebhookBinding, error) {
	if s == nil || connectionID == "" {
		return WebhookBinding{}, ErrBindingNotFound
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	b, ok := s.bindings[connectionID]
	if !ok {
		return WebhookBinding{}, ErrBindingNotFound
	}
	return b, nil
}

func (s *MemoryWebhookBindingStore) ListBySource(_ context.Context, source string) ([]WebhookBinding, error) {
	if s == nil {
		return nil, nil
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var out []WebhookBinding
	for _, b := range s.bindings {
		if b.Enabled && b.Source == source {
			out = append(out, b)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ConnectionID < out[j].ConnectionID })
	return out, nil
}

// IsValidConnectionID checks that a connection_id path param is safe.
func IsValidConnectionID(s string) bool {
	if len(s) < 3 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}
