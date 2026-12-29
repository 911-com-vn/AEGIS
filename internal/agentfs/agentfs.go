// Package agentfs implements AG-09: a Postgres-backed shared file store for
// workspaces and work items over internal/pages (0071_playbooks.sql,
// kind = "agentfs"), with fail-closed framework-resolved namespaces and quotas.
//
// Security invariant: namespace placeholders ({workspace_id}, {user_id},
// {work_item_id}) are ALWAYS resolved from verified framework identity, NEVER
// from model-supplied arguments. Missing identity fails closed.
package agentfs

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/redact"
)

const (
	KindAgentFS = "agentfs"

	DefaultMaxFileBytes      = 256 << 10 // matches pages.MaxContent (256 KiB)
	DefaultMaxNamespaceBytes = 20 << 20  // 20 MiB per namespace
	MaxSearchHits            = 20
	MaxSearchLineChars       = 400
)

var (
	ErrIdentityRequired   = errors.New("agentfs_identity_required")
	ErrNamespaceForbidden = errors.New("agentfs_namespace_forbidden")
	ErrQuotaExceeded      = errors.New("agentfs_quota_exceeded")
	ErrReadOnly           = errors.New("agentfs_read_only")
	ErrSecretContent      = errors.New("agentfs_content_contains_secret")
	ErrInvalidLineRange   = errors.New("agentfs_invalid_line_range")
)

// AccessOptions shapes what an agent or caller can do in a resolved namespace.
type AccessOptions struct {
	MaxFileBytes      int
	MaxNamespaceBytes int
	ReadOnly          bool
}

// Identity carries the verified framework context used to resolve namespaces.
// None of these fields may come from untrusted model tool arguments.
type Identity struct {
	Principal  auth.Principal
	Workspace  string
	WorkItemID string
}

// ResolvedSpace is a verified, immutable namespace bound to one owner.
type ResolvedSpace struct {
	Space pages.Space
	Opts  AccessOptions
}

// ResolveNamespace binds a namespace template (e.g. "user/{user_id}",
// "workitem/{work_item_id}", "shared") strictly from verified framework
// Identity. Missing required identity fails closed with ErrIdentityRequired.
// If requestedOwner is non-empty and differs from the resolved owner, returns
// ErrNamespaceForbidden (an agent cannot request another user's space).
func ResolveNamespace(template string, id Identity, requestedOwner string, opts AccessOptions) (ResolvedSpace, error) {
	ws := strings.TrimSpace(id.Workspace)
	if ws == "" {
		return ResolvedSpace{}, fmt.Errorf("%w: workspace_id", ErrIdentityRequired)
	}
	if !id.Principal.HasWorkspaceAccess(ws) {
		return ResolvedSpace{}, ErrNamespaceForbidden
	}
	tpl := strings.TrimSpace(template)
	if tpl == "" {
		tpl = "shared"
	}
	owner := tpl
	if strings.Contains(owner, "{user_id}") {
		uid := strings.TrimSpace(id.Principal.ID)
		if uid == "" {
			return ResolvedSpace{}, fmt.Errorf("%w: user_id", ErrIdentityRequired)
		}
		owner = strings.ReplaceAll(owner, "{user_id}", uid)
	}
	if strings.Contains(owner, "{work_item_id}") {
		wid := strings.TrimSpace(id.WorkItemID)
		if wid == "" {
			return ResolvedSpace{}, fmt.Errorf("%w: work_item_id", ErrIdentityRequired)
		}
		owner = strings.ReplaceAll(owner, "{work_item_id}", wid)
	}
	if strings.Contains(owner, "{workspace_id}") {
		owner = strings.ReplaceAll(owner, "{workspace_id}", ws)
	}
	if strings.ContainsAny(owner, "{}") {
		return ResolvedSpace{}, fmt.Errorf("%w: unresolved placeholder", ErrIdentityRequired)
	}
	// Reject any attempt by a caller/model to ask for another namespace/user.
	if req := strings.TrimSpace(requestedOwner); req != "" && req != owner {
		return ResolvedSpace{}, ErrNamespaceForbidden
	}
	if opts.MaxFileBytes <= 0 || opts.MaxFileBytes > pages.MaxContent {
		opts.MaxFileBytes = DefaultMaxFileBytes
	}
	if opts.MaxNamespaceBytes <= 0 {
		opts.MaxNamespaceBytes = DefaultMaxNamespaceBytes
	}
	return ResolvedSpace{
		Space: pages.Space{WorkspaceID: ws, Kind: KindAgentFS, Owner: owner},
		Opts:  opts,
	}, nil
}

// Store persists versioned shared files in Postgres using internal/pages.
type Store struct {
	Pages pages.Store
}

// New creates a Store over a pgx pool or transaction.
func New(db pages.DB) Store {
	return Store{Pages: pages.Store{DB: db}}
}

// List returns active files inside the resolved namespace.
func (s Store) List(ctx context.Context, rs ResolvedSpace) ([]pages.Page, error) {
	all, err := s.Pages.List(ctx, rs.Space)
	if err != nil {
		return nil, err
	}
	out := make([]pages.Page, 0, len(all))
	for _, p := range all {
		if !p.Deleted {
			out = append(out, p)
		}
	}
	return out, nil
}

// Read returns one revision (or current when revision == 0).
func (s Store) Read(ctx context.Context, rs ResolvedSpace, path string, revision int) (pages.Revision, error) {
	return s.Pages.Read(ctx, rs.Space, path, revision)
}

// Write creates or updates a file with optimistic concurrency, secret guard,
// per-file byte limit, and per-namespace byte quota.
func (s Store) Write(ctx context.Context, rs ResolvedSpace, c pages.Change) (pages.Revision, error) {
	if rs.Opts.ReadOnly {
		return pages.Revision{}, ErrReadOnly
	}
	if len(c.Content) > rs.Opts.MaxFileBytes {
		return pages.Revision{}, fmt.Errorf("%w: file exceeds %d bytes", ErrQuotaExceeded, rs.Opts.MaxFileBytes)
	}
	if _, n := redact.Redact(c.Content); n > 0 {
		return pages.Revision{}, ErrSecretContent
	}
	// Check namespace total byte quota across active files.
	used, err := s.namespaceBytes(ctx, rs.Space, c.Path)
	if err != nil {
		return pages.Revision{}, err
	}
	if used+len(c.Content) > rs.Opts.MaxNamespaceBytes {
		return pages.Revision{}, fmt.Errorf("%w: namespace exceeds %d bytes", ErrQuotaExceeded, rs.Opts.MaxNamespaceBytes)
	}
	return s.Pages.Write(ctx, rs.Space, c)
}

// ReplaceLines updates lines [startLine..endLine] (1-indexed, inclusive) in an
// existing file using optimistic concurrency against baseRevision.
func (s Store) ReplaceLines(ctx context.Context, rs ResolvedSpace, path string, baseRevision, startLine, endLine int, replacement, author, comment string) (pages.Revision, error) {
	if rs.Opts.ReadOnly {
		return pages.Revision{}, ErrReadOnly
	}
	cur, err := s.Pages.Read(ctx, rs.Space, path, 0)
	if err != nil {
		return pages.Revision{}, err
	}
	if cur.Deleted {
		return pages.Revision{}, pages.ErrNotFound
	}
	if baseRevision != cur.Revision {
		return pages.Revision{}, &pages.ConflictError{Current: cur.Revision}
	}
	lines := strings.Split(cur.Content, "\n")
	if startLine < 1 || endLine < startLine || endLine > len(lines) {
		return pages.Revision{}, ErrInvalidLineRange
	}
	newLines := make([]string, 0, len(lines))
	newLines = append(newLines, lines[:startLine-1]...)
	newLines = append(newLines, strings.Split(replacement, "\n")...)
	newLines = append(newLines, lines[endLine:]...)
	return s.Write(ctx, rs, pages.Change{
		Path:    path,
		Base:    baseRevision,
		Content: strings.Join(newLines, "\n"),
		Author:  author,
		Comment: comment,
	})
}

// SearchHit is one bounded content match inside a resolved namespace.
type SearchHit struct {
	Path       string `json:"path"`
	Revision   int    `json:"revision"`
	LineNumber int    `json:"line_number"`
	Line       string `json:"line"`
}

// Search scans active files in the namespace for query (case-insensitive).
func (s Store) Search(ctx context.Context, rs ResolvedSpace, query string) ([]SearchHit, error) {
	needle := strings.ToLower(strings.TrimSpace(query))
	if needle == "" {
		return []SearchHit{}, nil
	}
	files, err := s.List(ctx, rs)
	if err != nil {
		return nil, err
	}
	var hits []SearchHit
	for _, f := range files {
		rev, err := s.Pages.Read(ctx, rs.Space, f.Path, 0)
		if err != nil || rev.Deleted {
			continue
		}
		for idx, line := range strings.Split(rev.Content, "\n") {
			if strings.Contains(strings.ToLower(line), needle) {
				if len(line) > MaxSearchLineChars {
					line = line[:MaxSearchLineChars] + "..."
				}
				hits = append(hits, SearchHit{
					Path:       rev.Path,
					Revision:   rev.Revision,
					LineNumber: idx + 1,
					Line:       line,
				})
				if len(hits) >= MaxSearchHits {
					return hits, nil
				}
			}
		}
	}
	return hits, nil
}

func (s Store) namespaceBytes(ctx context.Context, sp pages.Space, excludePath string) (int, error) {
	normExclude, _ := pages.NormalizePath(excludePath)
	all, err := s.Pages.List(ctx, sp)
	if err != nil {
		return 0, err
	}
	total := 0
	for _, p := range all {
		if p.Deleted || p.Path == normExclude {
			continue
		}
		rev, err := s.Pages.Read(ctx, sp, p.Path, 0)
		if err != nil || rev.Deleted {
			continue
		}
		total += len(rev.Content)
	}
	return total, nil
}
