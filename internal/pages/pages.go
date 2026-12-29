// Package pages keeps text pages with versions in named spaces.
//
// Every change is a new revision, a delete too, and a revision never changes.
// A write names the revision it was based on: if another one is current by then
// it is refused, so nobody overwrites a change they have not seen.
package pages

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
)

const (
	MaxContent   = 256 << 10 // bytes of a page
	MaxPages     = 500       // of a space, without deleted ones
	MaxRevisions = 200       // kept of a page
	maxPath      = 200
	maxComment   = 1000
)

var (
	ErrNotFound  = errors.New("page_not_found")
	ErrPath      = errors.New("invalid_path")
	ErrContent   = errors.New("invalid_content")
	ErrTooLarge  = errors.New("page_too_large")
	ErrSpaceFull = errors.New("too_many_pages")
)

// ConflictError says that a write was based on a revision that is not current.
type ConflictError struct {
	Current int  // 0: there is no such page
	Deleted bool // the current revision is a delete
}

func (e *ConflictError) Error() string {
	return fmt.Sprintf("revision_conflict: the current revision is %d", e.Current)
}

// Space is a set of pages. Owner is "" for the workspace itself.
type Space struct{ WorkspaceID, Kind, Owner string }

// Page is one line of the list of a space.
type Page struct {
	Path      string    `json:"path"`
	Revision  int       `json:"revision"`
	Deleted   bool      `json:"deleted"`
	Title     string    `json:"title"`
	FirstLine string    `json:"first_line"`
	Author    string    `json:"author"`
	UpdatedAt time.Time `json:"updated_at"`
}

// Revision is one version of a page. History leaves Content empty.
type Revision struct {
	Path       string    `json:"path"`
	Revision   int       `json:"revision"`
	Current    int       `json:"current_revision"`
	Content    string    `json:"content"`
	SHA256     string    `json:"sha256"`
	Deleted    bool      `json:"deleted"`
	Author     string    `json:"author"`
	ProposedBy string    `json:"proposed_by,omitempty"`
	Comment    string    `json:"comment"`
	CreatedAt  time.Time `json:"created_at"`
}

// Change is what a write adds. Base 0 creates a page.
type Change struct {
	Path, Content               string
	Base                        int
	Author, ProposedBy, Comment string
}

// DB is a pool, or the transaction that a call has to be part of.
type DB interface {
	Begin(ctx context.Context) (pgx.Tx, error)
	Exec(ctx context.Context, sql string, args ...any) (pgconn.CommandTag, error)
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Store keeps pages in Postgres.
type Store struct{ DB DB }

var segment = regexp.MustCompile(`^[a-z0-9_][a-z0-9_.-]*$`)

// NormalizePath returns the one spelling of a page's path: relative, lower case,
// ending in .md. Anything that could mean a place outside the space is refused.
func NormalizePath(raw string) (string, error) {
	p := strings.ToLower(strings.TrimSpace(raw))
	if p == "" || p[0] == '/' {
		return "", ErrPath
	}
	for _, part := range strings.Split(p, "/") {
		if part != "" && part != "." && !segment.MatchString(part) {
			return "", ErrPath
		}
	}
	p = path.Clean(p)
	if len(p) > maxPath || strings.Count(p, "/") > 7 || !strings.HasSuffix(p, ".md") {
		return "", ErrPath
	}
	return p, nil
}

// CheckContent says whether a text can be a page.
func CheckContent(s string) error {
	if len(s) > MaxContent {
		return ErrTooLarge
	}
	if strings.TrimSpace(s) == "" || !utf8.ValidString(s) || strings.ContainsRune(s, 0) {
		return ErrContent
	}
	return nil
}

func short(s string, limit int) string {
	s = strings.Join(strings.Fields(strings.ToValidUTF8(strings.ReplaceAll(s, "\x00", ""), "")), " ")
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit-3], "") + "…"
	}
	return s
}

// headline is the title of a page and its first line of text.
func headline(content, pagePath string) (title, first string) {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if heading, ok := strings.CutPrefix(line, "# "); ok && title == "" {
			title = heading
		} else if !strings.HasPrefix(line, "#") {
			first = line
			break
		}
	}
	if strings.TrimSpace(title) == "" {
		title = strings.TrimSuffix(path.Base(pagePath), ".md")
	}
	return short(title, 120), short(first, 160)
}

func (s Store) inTx(ctx context.Context, fn func(tx pgx.Tx) error) error {
	tx, err := s.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(context.WithoutCancel(ctx)) }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// Lock returns the ID of a space, which it creates if need be. Until the end of
// the transaction nobody else can change the space.
func Lock(ctx context.Context, tx pgx.Tx, sp Space) (id int64, err error) {
	if _, err = tx.Exec(ctx, `INSERT INTO page_spaces (workspace_id, kind, owner_id) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		sp.WorkspaceID, sp.Kind, sp.Owner); err != nil {
		return 0, err
	}
	err = tx.QueryRow(ctx, `SELECT id FROM page_spaces WHERE workspace_id = $1 AND kind = $2 AND owner_id = $3 FOR UPDATE`,
		sp.WorkspaceID, sp.Kind, sp.Owner).Scan(&id)
	return id, err
}

// Write adds a revision and returns it. A text that is already current adds none.
func (s Store) Write(ctx context.Context, sp Space, c Change) (Revision, error) {
	if err := CheckContent(c.Content); err != nil {
		return Revision{}, err
	}
	return s.add(ctx, sp, c, false)
}

// Delete ends a page with a revision that says so. Restore brings it back.
func (s Store) Delete(ctx context.Context, sp Space, c Change) (Revision, error) {
	c.Content = ""
	return s.add(ctx, sp, c, true)
}

// Restore makes the text of an old revision current again.
func (s Store) Restore(ctx context.Context, sp Space, c Change, revision int) (Revision, error) {
	old, err := s.Read(ctx, sp, c.Path, revision)
	if err != nil {
		return Revision{}, err
	}
	if old.Deleted {
		return Revision{}, ErrContent
	}
	c.Content = old.Content
	if c.Comment == "" {
		c.Comment = fmt.Sprintf("Restored revision %d", old.Revision)
	}
	return s.Write(ctx, sp, c)
}

func (s Store) add(ctx context.Context, sp Space, c Change, deleted bool) (out Revision, err error) {
	if c.Path, err = NormalizePath(c.Path); err != nil {
		return out, err
	}
	err = s.inTx(ctx, func(tx pgx.Tx) error {
		spaceID, err := Lock(ctx, tx, sp)
		if err != nil {
			return err
		}
		var pageID int64
		var current int
		gone := true
		if err := tx.QueryRow(ctx, `SELECT id, revision, deleted FROM pages WHERE space_id = $1 AND path = $2`,
			spaceID, c.Path).Scan(&pageID, &current, &gone); err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if c.Base != current {
			return &ConflictError{Current: current, Deleted: current > 0 && gone}
		}
		if deleted && gone {
			return ErrNotFound
		}
		sum := sha256.Sum256([]byte(c.Content))
		hash := hex.EncodeToString(sum[:])
		if !gone && !deleted {
			now, err := (Store{tx}).Read(ctx, sp, c.Path, 0)
			if err != nil {
				return err
			}
			if now.SHA256 == hash {
				out = now
				return nil
			}
		}
		if gone {
			var n int
			if err := tx.QueryRow(ctx, `SELECT count(*) FROM pages WHERE space_id = $1 AND NOT deleted`, spaceID).Scan(&n); err != nil {
				return err
			}
			if n >= MaxPages {
				return ErrSpaceFull
			}
		}
		title, first := headline(c.Content, c.Path)
		out = Revision{Path: c.Path, Revision: current + 1, Current: current + 1, Content: c.Content, SHA256: hash, Deleted: deleted,
			Author: c.Author, ProposedBy: c.ProposedBy, Comment: short(c.Comment, maxComment)}
		if err := tx.QueryRow(ctx, `INSERT INTO pages (space_id, path, revision, deleted, title, first_line) VALUES ($1,$2,$3,$4,$5,$6)
			ON CONFLICT (space_id, path) DO UPDATE SET revision = EXCLUDED.revision, deleted = EXCLUDED.deleted,
				title = CASE WHEN EXCLUDED.deleted THEN pages.title ELSE EXCLUDED.title END, first_line = EXCLUDED.first_line
			RETURNING id`, spaceID, c.Path, out.Revision, deleted, title, first).Scan(&pageID); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `INSERT INTO page_revisions (page_id, revision, content, sha256, deleted, author, proposed_by, comment)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8) RETURNING created_at`,
			pageID, out.Revision, out.Content, hash, deleted, out.Author, out.ProposedBy, out.Comment).Scan(&out.CreatedAt); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `DELETE FROM page_revisions WHERE page_id = $1 AND revision <= $2`, pageID, out.Revision-MaxRevisions)
		return err
	})
	if err != nil {
		return Revision{}, err
	}
	return out, nil
}

const ofSpace = ` FROM pages p JOIN page_spaces s ON s.id = p.space_id JOIN page_revisions r ON r.page_id = p.id
	WHERE s.workspace_id = $1 AND s.kind = $2 AND s.owner_id = $3`

// List returns the pages of a space, deleted ones last.
func (s Store) List(ctx context.Context, sp Space) ([]Page, error) {
	rows, err := s.DB.Query(ctx, `SELECT p.path, p.revision, p.deleted, p.title, p.first_line, r.author, r.created_at`+ofSpace+
		` AND r.revision = p.revision ORDER BY p.deleted, p.path LIMIT 2000`, sp.WorkspaceID, sp.Kind, sp.Owner)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (p Page, err error) {
		err = row.Scan(&p.Path, &p.Revision, &p.Deleted, &p.Title, &p.FirstLine, &p.Author, &p.UpdatedAt)
		return p, err
	})
	if out == nil {
		out = []Page{}
	}
	return out, err
}

// Read returns one revision, or the current one for 0. The current revision of
// a deleted page is its delete.
func (s Store) Read(ctx context.Context, sp Space, pagePath string, revision int) (Revision, error) {
	pagePath, err := NormalizePath(pagePath)
	if err != nil {
		return Revision{}, err
	}
	r := Revision{Path: pagePath}
	err = s.DB.QueryRow(ctx, `SELECT p.revision, r.revision, r.content, r.sha256, r.deleted, r.author, r.proposed_by, r.comment, r.created_at`+ofSpace+
		` AND p.path = $4 AND r.revision = CASE WHEN $5::int = 0 THEN p.revision ELSE $5::int END`,
		sp.WorkspaceID, sp.Kind, sp.Owner, pagePath, revision).
		Scan(&r.Current, &r.Revision, &r.Content, &r.SHA256, &r.Deleted, &r.Author, &r.ProposedBy, &r.Comment, &r.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return Revision{}, ErrNotFound
	}
	return r, err
}

// History returns the revisions of a page without their text, newest first.
func (s Store) History(ctx context.Context, sp Space, pagePath string) ([]Revision, error) {
	pagePath, err := NormalizePath(pagePath)
	if err != nil {
		return nil, err
	}
	rows, err := s.DB.Query(ctx, `SELECT p.revision, r.revision, r.sha256, r.deleted, r.author, r.proposed_by, r.comment, r.created_at`+ofSpace+
		` AND p.path = $4 ORDER BY r.revision DESC`, sp.WorkspaceID, sp.Kind, sp.Owner, pagePath)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Revision, error) {
		r := Revision{Path: pagePath}
		err := row.Scan(&r.Current, &r.Revision, &r.SHA256, &r.Deleted, &r.Author, &r.ProposedBy, &r.Comment, &r.CreatedAt)
		return r, err
	})
	if err == nil && len(out) == 0 {
		return nil, ErrNotFound
	}
	return out, err
}
