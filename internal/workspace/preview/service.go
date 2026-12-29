package preview

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/redact"
)

const maxPreviewRespBytes = 16 << 20 // 16 MiB cap on proxied preview responses

type RegisterInput struct {
	ArtifactID  string
	WorkspaceID string
	CreatorID   string
	UpstreamID  string
	Scope       string
}

// RegisterTarget registers a preview target bound to an already-registered
// tunnel/sandbox upstream. Only admins may publish with scope=public.
func (s *Service) RegisterTarget(ctx context.Context, p auth.Principal, in RegisterInput) (Target, error) {
	if in.ArtifactID == "" || in.WorkspaceID == "" || in.UpstreamID == "" || in.CreatorID == "" {
		return Target{}, ErrInvalidInput
	}
	if !p.HasWorkspaceAccess(in.WorkspaceID) {
		return Target{}, ErrNotFound
	}
	scope := in.Scope
	if scope == "" {
		scope = ScopePrivate
	}
	if !validScope(scope) {
		return Target{}, ErrInvalidInput
	}
	if scope == ScopePublic && !isAdmin(p) {
		return Target{}, ErrForbidden
	}
	if _, err := s.cfg.Store.GetUpstream(ctx, in.WorkspaceID, in.UpstreamID); err != nil {
		return Target{}, ErrUpstreamNotRegistered
	}
	t := Target{
		ArtifactID: in.ArtifactID, WorkspaceID: in.WorkspaceID, CreatorID: in.CreatorID,
		UpstreamID: in.UpstreamID, Scope: scope, Enabled: true, CreatedAt: s.clock(),
	}
	if scope == ScopePublic {
		t.PublishedBy = p.ID
	}
	if err := s.cfg.Store.RegisterTarget(ctx, t); err != nil {
		return Target{}, err
	}
	return t, nil
}

// SetScope changes access scope; public requires an explicit admin publish.
func (s *Service) SetScope(ctx context.Context, p auth.Principal, artifactID, scope string) (Target, error) {
	if !validScope(scope) {
		return Target{}, ErrInvalidInput
	}
	t, err := s.cfg.Store.GetTarget(ctx, artifactID)
	if err != nil {
		return Target{}, ErrNotFound
	}
	if !p.HasWorkspaceAccess(t.WorkspaceID) && !isAdmin(p) {
		return Target{}, ErrNotFound
	}
	if t.CreatorID != p.ID && !isAdmin(p) {
		return Target{}, ErrForbidden
	}
	if scope == ScopePublic {
		if !isAdmin(p) {
			return Target{}, ErrForbidden
		}
		t.PublishedBy = p.ID
	} else {
		t.PublishedBy = ""
	}
	t.Scope = scope
	if err := s.cfg.Store.SaveTarget(ctx, t); err != nil {
		return Target{}, err
	}
	return t, nil
}

// Authorize enforces private|team|public scope (§5.3).
func (s *Service) Authorize(ctx context.Context, artifactID string, p auth.Principal) (Target, error) {
	t, err := s.cfg.Store.GetTarget(ctx, artifactID)
	if err != nil {
		return Target{}, ErrNotFound
	}
	if !t.Enabled {
		return Target{}, ErrNotFound
	}
	switch t.Scope {
	case ScopePrivate:
		if isAdmin(p) || (p.ID != "" && p.ID == t.CreatorID && p.HasWorkspaceAccess(t.WorkspaceID)) {
			return t, nil
		}
		return Target{}, ErrForbidden
	case ScopeTeam:
		if isAdmin(p) || (p.ID != "" && p.HasWorkspaceAccess(t.WorkspaceID)) {
			return t, nil
		}
		return Target{}, ErrForbidden
	case ScopePublic:
		// Public is valid ONLY when an admin explicitly published it.
		if t.PublishedBy != "" {
			return t, nil
		}
		return Target{}, ErrForbidden
	default:
		return Target{}, ErrForbidden
	}
}

var hopByHop = map[string]bool{
	"Connection": true, "Keep-Alive": true, "Proxy-Authenticate": true,
	"Proxy-Authorization": true, "Te": true, "Trailer": true,
	"Transfer-Encoding": true, "Upgrade": true, "Content-Length": true,
}

// Proxy authorizes the caller and forwards only to the registered upstream.
// No request-provided URL is ever used (SSRF).
func (s *Service) Proxy(ctx context.Context, artifactID, path string, p auth.Principal) (Response, error) {
	t, err := s.Authorize(ctx, artifactID, p)
	if err != nil {
		return Response{}, err
	}
	up, err := s.cfg.Store.GetUpstream(ctx, t.WorkspaceID, t.UpstreamID)
	if err != nil {
		return Response{}, ErrUpstreamNotRegistered
	}
	if !validUpstreamURL(up.BaseURL) {
		return Response{}, ErrSSRFBlocked
	}
	// Sanitize path: only relative paths, no traversal (raw or percent-encoded), control chars, or scheme override.
	if strings.Contains(path, "://") || strings.Contains(path, "..") || strings.ContainsAny(path, "\r\n\x00\\") {
		return Response{}, ErrInvalidInput
	}
	if unescaped, uerr := url.PathUnescape(path); uerr != nil || strings.Contains(unescaped, "..") || strings.ContainsAny(unescaped, "\r\n\x00\\") {
		return Response{}, ErrInvalidInput
	}
	if path == "" {
		path = "/"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	base, err := url.Parse(up.BaseURL)
	if err != nil {
		return Response{}, ErrSSRFBlocked
	}
	target := *base
	target.Path = strings.TrimRight(base.Path, "/") + path

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, target.String(), nil)
	if err != nil {
		return Response{}, ErrInvalidInput
	}
	req.Header.Set("X-AEGIS-Artifact", artifactID)
	resp, err := s.doer().Do(req)
	if err != nil {
		return Response{}, err
	}
	defer resp.Body.Close()
	body, err := redact.ReadBounded(resp.Body, maxPreviewRespBytes)
	if err != nil {
		return Response{}, err
	}
	hdr := http.Header{}
	for k, vals := range resp.Header {
		if hopByHop[http.CanonicalHeaderKey(k)] {
			continue
		}
		for _, v := range vals {
			hdr.Add(k, v)
		}
	}
	hdr.Set("X-Content-Type-Options", "nosniff")
	hdr.Set("X-Frame-Options", "DENY")
	hdr.Set("Cache-Control", "private, no-store")
	hdr.Set("Content-Security-Policy", "default-src 'self'")
	return Response{StatusCode: resp.StatusCode, Header: hdr, Body: body}, nil
}

func validUpstreamURL(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	if u.Scheme != "https" && u.Scheme != "tunnel" && u.Scheme != "sandbox" {
		return false
	}
	if u.User != nil || u.Host == "" {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(u.Hostname()), "."))
	if host == "" || host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return false
	}
	if ip := net.ParseIP(host); ip != nil {
		return !redact.IsBlockedIP(ip)
	}
	return true
}
