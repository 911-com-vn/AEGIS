// Package docpages implements AG-12: workspace-scoped page-based knowledge
// backed by internal/pages (0071_playbooks.sql page_spaces / pages /
// page_revisions with kind = "docs").
//
// Documents are stored as versioned Markdown pages with immutable SHA-256
// revisions. Agents can browse the tree, run bounded text/grep search without
// needing a vector database, read full pages, and cite specific revisions that
// callers and scorers can later verify for drift.
package docpages

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/redact"
)

const (
	KindDocs              = "docs"
	DefaultSearchBytes    = 32_000
	MaxSearchBytes        = 64_000
	MaxSearchAlternatives = 3
	MaxSearchQueryLen     = 500
	MaxSearchMatchesPage  = 20
	MaxSearchLineChars    = 400
	MaxIngestBatchFiles   = 200
)

var (
	ErrInvalidQuery = errors.New("invalid_search_query")
	ErrSecret       = errors.New("content_contains_secret")
	ErrBatchTooBig  = errors.New("ingest_batch_too_large")
	ErrUnsafeRoot   = errors.New("unsafe_ingest_path")
)

// Space returns the workspace's page-based docs space.
func Space(workspaceID string) pages.Space {
	return pages.Space{WorkspaceID: workspaceID, Kind: KindDocs, Owner: ""}
}

// Store provides page-based knowledge operations over Postgres pages.Store.
type Store struct {
	Pages pages.Store
}

// New constructs a Store over a pgx pool or transaction.
func New(db pages.DB) Store {
	return Store{Pages: pages.Store{DB: db}}
}

// FileInput is one Markdown file submitted for batch ingestion.
type FileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// IngestReport summarizes one ingest pass.
type IngestReport struct {
	Created   int      `json:"created"`
	Updated   int      `json:"updated"`
	Unchanged int      `json:"unchanged"`
	Skipped   int      `json:"skipped"`
	Paths     []string `json:"paths"`
	Errors    []string `json:"errors,omitempty"`
}

// TreeEntry is one active page in a workspace docs tree.
type TreeEntry struct {
	Path      string `json:"path"`
	Revision  int    `json:"revision"`
	Title     string `json:"title"`
	FirstLine string `json:"first_line"`
	Author    string `json:"author"`
	UpdatedAt string `json:"updated_at"`
}

// LineMatch is one matching line inside a page.
type LineMatch struct {
	LineNumber int    `json:"line_number"`
	Line       string `json:"line"`
}

// SearchHit is one matching page with revision metadata for citation pinning.
type SearchHit struct {
	Path     string      `json:"path"`
	Revision int         `json:"revision"`
	SHA256   string      `json:"sha256"`
	Title    string      `json:"title"`
	Score    int         `json:"score"`
	Matches  []LineMatch `json:"matches"`
}

// SearchResult is the bounded result of searching workspace doc pages.
type SearchResult struct {
	Query        string      `json:"query"`
	Alternatives []string    `json:"alternatives,omitempty"`
	Hits         []SearchHit `json:"hits"`
	Truncated    bool        `json:"truncated"`
}

// Citation identifies a specific page revision observed during a run.
type Citation struct {
	Path     string `json:"path"`
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256,omitempty"`
}

// CitationStatus reports whether a citation still matches the current page.
type CitationStatus struct {
	Path            string `json:"path"`
	CitedRevision   int    `json:"cited_revision"`
	CitedSHA256     string `json:"cited_sha256,omitempty"`
	Status          string `json:"status"` // valid | changed | deleted | not_found | invalid
	CurrentRevision int    `json:"current_revision,omitempty"`
	CurrentSHA256   string `json:"current_sha256,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

const (
	CitationValid    = "valid"
	CitationChanged  = "changed"
	CitationDeleted  = "deleted"
	CitationNotFound = "not_found"
	CitationInvalid  = "invalid"
)

// Write writes a single doc page with optimistic concurrency and secret guard.
func (s Store) Write(ctx context.Context, workspaceID string, c pages.Change) (pages.Revision, error) {
	if _, n := redact.Redact(c.Content); n > 0 {
		return pages.Revision{}, ErrSecret
	}
	return s.Pages.Write(ctx, Space(workspaceID), c)
}

// Delete soft-deletes a doc page (creating a delete revision).
func (s Store) Delete(ctx context.Context, workspaceID string, c pages.Change) (pages.Revision, error) {
	return s.Pages.Delete(ctx, Space(workspaceID), c)
}

// Read returns one revision (or current when revision == 0).
func (s Store) Read(ctx context.Context, workspaceID, pagePath string, revision int) (pages.Revision, error) {
	return s.Pages.Read(ctx, Space(workspaceID), pagePath, revision)
}

// History returns revision metadata (newest first) for a doc page.
func (s Store) History(ctx context.Context, workspaceID, pagePath string) ([]pages.Revision, error) {
	return s.Pages.History(ctx, Space(workspaceID), pagePath)
}

// Tree lists non-deleted pages in the workspace docs space, optionally filtered by path prefix.
func (s Store) Tree(ctx context.Context, workspaceID, prefix string) ([]TreeEntry, error) {
	all, err := s.Pages.List(ctx, Space(workspaceID))
	if err != nil {
		return nil, err
	}
	normPrefix := strings.ToLower(strings.TrimPrefix(strings.TrimSpace(prefix), "/"))
	out := make([]TreeEntry, 0, len(all))
	for _, pg := range all {
		if pg.Deleted {
			continue
		}
		if normPrefix != "" && !strings.HasPrefix(pg.Path, normPrefix) {
			continue
		}
		out = append(out, TreeEntry{
			Path:      pg.Path,
			Revision:  pg.Revision,
			Title:     pg.Title,
			FirstLine: pg.FirstLine,
			Author:    pg.Author,
			UpdatedAt: pg.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
		})
	}
	return out, nil
}

// IngestFiles upserts a batch of Markdown files into the workspace docs space.
// Unchanged files (same SHA-256) do not create new revisions.
func (s Store) IngestFiles(ctx context.Context, workspaceID string, files []FileInput, author, comment string) (IngestReport, error) {
	if len(files) > MaxIngestBatchFiles {
		return IngestReport{}, ErrBatchTooBig
	}
	if strings.TrimSpace(author) == "" {
		author = "system:docpages"
	}
	if strings.TrimSpace(comment) == "" {
		comment = "docs ingest"
	}
	rep := IngestReport{Paths: []string{}}
	sp := Space(workspaceID)
	for _, f := range files {
		norm, err := pages.NormalizePath(f.Path)
		if err != nil {
			rep.Skipped++
			rep.Errors = append(rep.Errors, f.Path+": "+err.Error())
			continue
		}
		if err := pages.CheckContent(f.Content); err != nil {
			rep.Skipped++
			rep.Errors = append(rep.Errors, norm+": "+err.Error())
			continue
		}
		if _, n := redact.Redact(f.Content); n > 0 {
			rep.Skipped++
			rep.Errors = append(rep.Errors, norm+": "+ErrSecret.Error())
			continue
		}
		base := 0
		existed := false
		prevRev := 0
		if cur, err := s.Pages.Read(ctx, sp, norm, 0); err == nil {
			base = cur.Revision
			prevRev = cur.Revision
			existed = !cur.Deleted
		} else if !errors.Is(err, pages.ErrNotFound) {
			return rep, err
		}
		rev, err := s.Pages.Write(ctx, sp, pages.Change{
			Path:    norm,
			Content: f.Content,
			Base:    base,
			Author:  author,
			Comment: comment,
		})
		if err != nil {
			rep.Skipped++
			rep.Errors = append(rep.Errors, norm+": "+err.Error())
			continue
		}
		rep.Paths = append(rep.Paths, rev.Path)
		switch {
		case existed && rev.Revision == prevRev:
			rep.Unchanged++
		case existed:
			rep.Updated++
		default:
			rep.Created++
		}
	}
	sort.Strings(rep.Paths)
	return rep, nil
}

// IngestDir walks rootDir for Markdown (.md) files, blocking symlink escapes
// outside rootDir, and ingests them into the workspace docs space.
func (s Store) IngestDir(ctx context.Context, workspaceID, rootDir, author, comment string) (IngestReport, error) {
	absRoot, err := filepath.Abs(rootDir)
	if err != nil {
		return IngestReport{}, ErrUnsafeRoot
	}
	realRoot, err := filepath.EvalSymlinks(absRoot)
	if err != nil {
		return IngestReport{}, err
	}
	info, err := os.Stat(realRoot)
	if err != nil || !info.IsDir() {
		return IngestReport{}, ErrUnsafeRoot
	}
	var batch []FileInput
	walkErr := filepath.WalkDir(realRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		name := d.Name()
		if d.IsDir() {
			if p != realRoot && strings.HasPrefix(name, ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if strings.HasPrefix(name, ".") || !strings.HasSuffix(strings.ToLower(name), ".md") {
			return nil
		}
		// Reject symlinks escaping rootDir.
		resolved, rerr := filepath.EvalSymlinks(p)
		if rerr != nil {
			return nil
		}
		rel, rerr := filepath.Rel(realRoot, resolved)
		if rerr != nil || strings.HasPrefix(rel, "..") || filepath.IsAbs(rel) {
			return nil
		}
		data, rerr := os.ReadFile(resolved)
		if rerr != nil || len(data) > pages.MaxContent || !utf8.Valid(data) {
			return nil
		}
		batch = append(batch, FileInput{
			Path:    filepath.ToSlash(rel),
			Content: string(data),
		})
		if len(batch) >= MaxIngestBatchFiles {
			return fs.SkipAll
		}
		return nil
	})
	if walkErr != nil && !errors.Is(walkErr, fs.SkipAll) {
		return IngestReport{}, walkErr
	}
	return s.IngestFiles(ctx, workspaceID, batch, author, comment)
}

// Passages are the lines of the pages that best fit a task, each with the
// reference path@revision#line, for a prompt. It returns "" when nothing fits.
// The caller fences the result: pages are written by many people.
func (s Store) Passages(ctx context.Context, workspaceID, task string, maxBytes int) (string, error) {
	words := keywords(task, 1+MaxSearchAlternatives)
	if len(words) == 0 {
		return "", nil
	}
	found, err := s.Search(ctx, workspaceID, words[0], words[1:], MaxSearchBytes)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, hit := range found.Hits[:min(len(found.Hits), 3)] {
		for _, m := range hit.Matches[:min(len(hit.Matches), 4)] {
			line := fmt.Sprintf("%s@%d#%d: %s\n", hit.Path, hit.Revision, m.LineNumber, strings.TrimSpace(m.Line))
			if b.Len()+len(line) > maxBytes {
				return b.String(), nil
			}
			b.WriteString(line)
		}
	}
	return b.String(), nil
}

// keywords picks the longest distinct words of a text: a whole task never
// occurs in a page as it is written.
func keywords(text string, n int) []string {
	words := strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_' && r != '-'
	})
	slices.SortStableFunc(words, func(a, b string) int { return utf8.RuneCountInString(b) - utf8.RuneCountInString(a) })
	var out []string
	for _, w := range words {
		if utf8.RuneCountInString(w) >= 4 && !slices.Contains(out, w) {
			if out = append(out, w); len(out) == n {
				break
			}
		}
	}
	return out
}

// PrepareQuery normalizes primary + up to 3 distinct alternative search phrases.
func PrepareQuery(query string, alternatives []string) (string, []string, error) {
	norm := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if len(s) > MaxSearchQueryLen {
			s = strings.ToValidUTF8(s[:MaxSearchQueryLen], "")
			s = strings.TrimRight(s, " ")
		}
		return s
	}
	primary := norm(query)
	if primary == "" {
		return "", nil, ErrInvalidQuery
	}
	seen := map[string]struct{}{strings.ToLower(primary): {}}
	var distinct []string
	for _, alt := range alternatives {
		t := norm(alt)
		if t == "" {
			continue
		}
		key := strings.ToLower(t)
		if _, dup := seen[key]; dup {
			continue
		}
		seen[key] = struct{}{}
		distinct = append(distinct, t)
		if len(distinct) == MaxSearchAlternatives {
			break
		}
	}
	return primary, distinct, nil
}

// Search performs bounded, deterministic text/grep search across all active
// pages of a workspace (no vector embeddings required).
func (s Store) Search(ctx context.Context, workspaceID, query string, alternatives []string, maxOutputBytes int) (SearchResult, error) {
	primary, alts, err := PrepareQuery(query, alternatives)
	if err != nil {
		return SearchResult{}, err
	}
	if maxOutputBytes <= 0 {
		maxOutputBytes = DefaultSearchBytes
	}
	if maxOutputBytes > MaxSearchBytes {
		maxOutputBytes = MaxSearchBytes
	}

	terms := make([]string, 0, 1+len(alts))
	terms = append(terms, strings.ToLower(primary))
	for _, a := range alts {
		terms = append(terms, strings.ToLower(a))
	}

	sp := Space(workspaceID)
	patterns := make([]string, len(terms))
	likeEscaper := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	for i, t := range terms {
		patterns[i] = "%" + likeEscaper.Replace(t) + "%"
	}

	// Single SQL query over active current revisions avoids N+1 Pages.Read loops.
	rows, err := s.Pages.DB.Query(ctx, `
		SELECT p.path, p.title, r.revision, r.sha256, r.content
		FROM page_spaces sp
		JOIN pages p ON p.space_id = sp.id
		JOIN page_revisions r ON r.page_id = p.id AND r.revision = p.revision
		WHERE sp.workspace_id = $1
		  AND sp.kind = $2
		  AND sp.owner_id = $3
		  AND NOT p.deleted
		  AND NOT r.deleted
		  AND (p.path ILIKE ANY($4) OR p.title ILIKE ANY($4) OR r.content ILIKE ANY($4))
		ORDER BY p.path ASC
	`, sp.WorkspaceID, sp.Kind, sp.Owner, patterns)
	if err != nil {
		return SearchResult{}, err
	}
	defer rows.Close()

	var hits []SearchHit
	for rows.Next() {
		var path, title, sha, content string
		var rev int
		if err := rows.Scan(&path, &title, &rev, &sha, &content); err != nil {
			return SearchResult{}, err
		}
		score, matches := scorePage(title, path, content, terms)
		if score == 0 {
			continue
		}
		hits = append(hits, SearchHit{
			Path:     path,
			Revision: rev,
			SHA256:   sha,
			Title:    title,
			Score:    score,
			Matches:  matches,
		})
	}
	if err := rows.Err(); err != nil {
		return SearchResult{}, err
	}

	sort.Slice(hits, func(i, j int) bool {
		if hits[i].Score != hits[j].Score {
			return hits[i].Score > hits[j].Score
		}
		return hits[i].Path < hits[j].Path
	})

	// Enforce strict output byte budget so search cannot blow up an agent context window.
	out := SearchResult{
		Query:        primary,
		Alternatives: alts,
		Hits:         []SearchHit{},
	}
	used := len(primary) + 64
	for _, h := range hits {
		cost := len(h.Path) + len(h.Title) + len(h.SHA256) + 96
		kept := make([]LineMatch, 0, len(h.Matches))
		for _, m := range h.Matches {
			mc := len(m.Line) + 32
			if used+cost+mc > maxOutputBytes {
				out.Truncated = true
				break
			}
			kept = append(kept, m)
			cost += mc
		}
		if len(kept) == 0 && len(h.Matches) > 0 {
			out.Truncated = true
			break
		}
		h.Matches = kept
		if used+cost > maxOutputBytes && len(out.Hits) > 0 {
			out.Truncated = true
			break
		}
		used += cost
		out.Hits = append(out.Hits, h)
	}
	return out, nil
}

func scorePage(title, pagePath, content string, lowerTerms []string) (int, []LineMatch) {
	score := 0
	lt := strings.ToLower(title)
	lp := strings.ToLower(pagePath)
	for i, term := range lowerTerms {
		weight := 2
		if i == 0 {
			weight = 4
		}
		if strings.Contains(lt, term) {
			score += weight * 3
		}
		if strings.Contains(lp, term) {
			score += weight * 2
		}
	}
	lines := strings.Split(content, "\n")
	var matches []LineMatch
	for idx, raw := range lines {
		low := strings.ToLower(raw)
		matched := false
		for i, term := range lowerTerms {
			if strings.Contains(low, term) {
				if i == 0 {
					score += 2
				} else {
					score++
				}
				matched = true
			}
		}
		if matched && len(matches) < MaxSearchMatchesPage {
			matches = append(matches, LineMatch{
				LineNumber: idx + 1,
				Line:       clipLine(raw, lowerTerms, MaxSearchLineChars),
			})
		}
	}
	return score, matches
}

func clipLine(line string, lowerTerms []string, limit int) string {
	line = strings.TrimRight(line, "\r")
	if len(line) <= limit {
		return line
	}
	low := strings.ToLower(line)
	pos := -1
	for _, t := range lowerTerms {
		if i := strings.Index(low, t); i >= 0 && (pos < 0 || i < pos) {
			pos = i
		}
	}
	if pos < 0 {
		return strings.ToValidUTF8(line[:limit], "") + "..."
	}
	start := pos - limit/3
	if start < 0 {
		start = 0
	}
	for start < len(line) && !utf8.RuneStart(line[start]) {
		start++
	}
	end := start + limit
	if end > len(line) {
		end = len(line)
	}
	for end > start && end < len(line) && !utf8.RuneStart(line[end]) {
		end--
	}
	prefix := ""
	if start > 0 {
		prefix = "..."
	}
	suffix := ""
	if end < len(line) {
		suffix = "..."
	}
	return prefix + line[start:end] + suffix
}

// VerifyCitation checks whether a cited page revision is still current and
// unmodified in workspaceID. Detects page edits, hash mismatches, and deletes.
func (s Store) VerifyCitation(ctx context.Context, workspaceID string, cit Citation) (CitationStatus, error) {
	norm, err := pages.NormalizePath(cit.Path)
	if err != nil {
		return CitationStatus{
			Path:          cit.Path,
			CitedRevision: cit.Revision,
			CitedSHA256:   cit.SHA256,
			Status:        CitationInvalid,
			Reason:        "invalid_path",
		}, nil
	}
	if cit.Revision < 1 {
		return CitationStatus{
			Path:          norm,
			CitedRevision: cit.Revision,
			CitedSHA256:   cit.SHA256,
			Status:        CitationInvalid,
			Reason:        "revision_required",
		}, nil
	}
	cur, err := s.Pages.Read(ctx, Space(workspaceID), norm, 0)
	if errors.Is(err, pages.ErrNotFound) {
		return CitationStatus{
			Path:          norm,
			CitedRevision: cit.Revision,
			CitedSHA256:   cit.SHA256,
			Status:        CitationNotFound,
			Reason:        "page_not_found",
		}, nil
	}
	if err != nil {
		return CitationStatus{}, err
	}
	if cur.Deleted {
		return CitationStatus{
			Path:            norm,
			CitedRevision:   cit.Revision,
			CitedSHA256:     cit.SHA256,
			Status:          CitationDeleted,
			CurrentRevision: cur.Revision,
			Reason:          "page_deleted",
		}, nil
	}
	if cur.Revision != cit.Revision {
		return CitationStatus{
			Path:            norm,
			CitedRevision:   cit.Revision,
			CitedSHA256:     cit.SHA256,
			Status:          CitationChanged,
			CurrentRevision: cur.Revision,
			CurrentSHA256:   cur.SHA256,
			Reason:          "page_revision_changed",
		}, nil
	}
	if cit.SHA256 != "" && !strings.EqualFold(cur.SHA256, strings.TrimSpace(cit.SHA256)) {
		return CitationStatus{
			Path:            norm,
			CitedRevision:   cit.Revision,
			CitedSHA256:     cit.SHA256,
			Status:          CitationChanged,
			CurrentRevision: cur.Revision,
			CurrentSHA256:   cur.SHA256,
			Reason:          "page_sha256_mismatch",
		}, nil
	}
	return CitationStatus{
		Path:            norm,
		CitedRevision:   cit.Revision,
		CitedSHA256:     cit.SHA256,
		Status:          CitationValid,
		CurrentRevision: cur.Revision,
		CurrentSHA256:   cur.SHA256,
	}, nil
}
