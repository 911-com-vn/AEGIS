// Package preview implements F20.1 / §5.3 App Preview & Publish proxy.
//
// A request can only be proxied to a tunnel/sandbox upstream that has been
// explicitly registered at runtime; arbitrary URLs are never proxied (SSRF).
// Scope private|team|public is enforced before forwarding with nosniff headers.
package preview

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/aegis/aegis/internal/auth"
)

const (
	ScopePrivate = "private"
	ScopeTeam    = "team"
	ScopePublic  = "public"
)

var (
	ErrNotFound             = errors.New("preview_not_found")
	ErrForbidden            = errors.New("preview.forbidden")
	ErrInvalidInput         = errors.New("preview.invalid_input")
	ErrUpstreamNotRegistered = errors.New("preview.upstream_not_registered")
	ErrSSRFBlocked          = errors.New("ssrf_blocked")
)

// Upstream is a registered tunnel/sandbox runtime target. BaseURL is fixed by
// the runtime registrar and never taken from an incoming HTTP request.
type Upstream struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Kind        string    `json:"kind"` // tunnel | sandbox
	BaseURL     string    `json:"base_url"`
	RegisteredAt time.Time `json:"registered_at"`
}

// Target is the preview/publish configuration for one artifact.
type Target struct {
	ArtifactID   string    `json:"artifact_id"`
	WorkspaceID  string    `json:"workspace_id"`
	CreatorID    string    `json:"creator_id"`
	UpstreamID   string    `json:"upstream_id"`
	Scope        string    `json:"scope"`
	PublishedBy  string    `json:"published_by,omitempty"`
	Enabled      bool      `json:"enabled"`
	CreatedAt    time.Time `json:"created_at"`
}

// Response is the proxied response returned to the caller.
type Response struct {
	StatusCode int
	Header     http.Header
	Body       []byte
}

// Store is implemented by MemoryStore and PostgresStore.
type Store interface {
	RegisterUpstream(ctx context.Context, u Upstream) error
	GetUpstream(ctx context.Context, workspaceID, id string) (Upstream, error)
	RegisterTarget(ctx context.Context, t Target) error
	GetTarget(ctx context.Context, artifactID string) (Target, error)
	SaveTarget(ctx context.Context, t Target) error
}

// Config wires Service to the authentication and HTTP seams.
type Config struct {
	Store Store
	Doer  HTTPDoer
	Now   func() time.Time
}

// HTTPDoer is the subset of http.Client used for proxying.
type HTTPDoer interface {
	Do(req *http.Request) (*http.Response, error)
}

// Service enforces preview scope and proxies only to registered upstreams.
type Service struct{ cfg Config }

func NewService(cfg Config) *Service {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	return &Service{cfg: cfg}
}

func (s *Service) clock() time.Time { return s.cfg.Now().UTC() }

func (s *Service) doer() HTTPDoer {
	if s.cfg.Doer != nil {
		return s.cfg.Doer
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func isAdmin(p auth.Principal) bool {
	for _, f := range p.Flags {
		if f == "agent.admin.console" || f == "org.admin" || f == "preview.publish" {
			return true
		}
	}
	for _, g := range p.Groups {
		if g == "admin" || g == "org_admin" || g == "preview_admin" {
			return true
		}
	}
	return false
}

func validScope(scope string) bool {
	return scope == ScopePrivate || scope == ScopeTeam || scope == ScopePublic
}
