package playbook

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/pages"
)

func testStore(t *testing.T) (Store, string) {
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	pool, err := pgxpool.New(context.Background(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	return New(pool), "ws_pb_" + time.Now().Format("150405.000000000")
}

func must[T any](v T, err error) func(t *testing.T) T {
	return func(t *testing.T) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// Many people save the same page at once. Each one that is refused merges and
// saves again, and in the end nobody's line is missing.
func TestEditorsAtOnceLoseNothing(t *testing.T) {
	st, ws := testStore(t)
	sp, ctx := Space(ws, "fac_a"), t.Context()
	must(st.Write(ctx, sp, pages.Change{Path: "a.md", Content: "start", Author: "usr_0"}))(t)
	const editors = 8
	var wg sync.WaitGroup
	conflicts := make(chan int, 1000)
	for i := range editors {
		wg.Go(func() {
			base, text := 1, "start"
			for {
				_, err := st.Write(ctx, sp, pages.Change{Path: "a.md", Content: fmt.Sprintf("%s\nline %d", text, i), Base: base, Author: "usr"})
				if err == nil {
					return
				}
				var c *pages.ConflictError
				if !errors.As(err, &c) || c.Current <= base {
					t.Errorf("editor %d: %v", i, err)
					return
				}
				conflicts <- i
				now, err := st.Read(ctx, sp, "a.md", 0)
				if err != nil {
					t.Error(err)
					return
				}
				base, text = now.Revision, now.Content
			}
		})
	}
	wg.Wait()
	now := must(st.Read(ctx, sp, "a.md", 0))(t)
	for i := range editors {
		if !strings.Contains(now.Content, fmt.Sprintf("line %d", i)) {
			t.Errorf("line %d is lost: %q", i, now.Content)
		}
	}
	if now.Revision != editors+1 || len(conflicts) == 0 {
		t.Errorf("revision %d after %d conflicts", now.Revision, len(conflicts))
	}
	if h := must(st.History(ctx, sp, "a.md"))(t); len(h) != editors+1 {
		t.Errorf("%d revisions", len(h))
	}
	// Two that create the same page: one of them learns about the other.
	must(st.Write(ctx, sp, pages.Change{Path: "new.md", Content: "one", Author: "usr_a"}))(t)
	var c *pages.ConflictError
	if _, err := st.Write(ctx, sp, pages.Change{Path: "NEW.md", Content: "two", Author: "usr_b"}); !errors.As(err, &c) || c.Current != 1 {
		t.Errorf("second create: %v", err)
	}
}

func TestDeleteRestoreAndLimits(t *testing.T) {
	st, ws := testStore(t)
	sp, ctx := Space(ws, ""), t.Context()
	must(st.Write(ctx, sp, pages.Change{Path: "a.md", Content: "# T\nfirst", Author: "usr_a"}))(t)
	if same := must(st.Write(ctx, sp, pages.Change{Path: "a.md", Content: "# T\nfirst", Base: 1, Author: "usr_b"}))(t); same.Revision != 1 {
		t.Errorf("the same text made revision %d", same.Revision)
	}
	must(st.Delete(ctx, sp, pages.Change{Path: "a.md", Base: 1, Author: "usr_a"}))(t)
	if b := must(st.Block(ctx, ws, ""))(t); b != "" {
		t.Errorf("a deleted page is in the prompt: %s", b)
	}
	if _, err := st.Restore(ctx, sp, pages.Change{Path: "a.md", Base: 1, Author: "usr_a"}, 1); err == nil {
		t.Error("restored on top of a revision that is not current")
	}
	back := must(st.Restore(ctx, sp, pages.Change{Path: "a.md", Base: 2, Author: "usr_c"}, 1))(t)
	if back.Revision != 3 || back.Content != "# T\nfirst" || back.Author != "usr_c" {
		t.Errorf("restored %+v", back)
	}
	for i := 3; i < pages.MaxRevisions+3; i++ {
		must(st.Write(ctx, sp, pages.Change{Path: "a.md", Content: fmt.Sprint(i), Base: i, Author: "usr_a"}))(t)
	}
	h := must(st.History(ctx, sp, "a.md"))(t)
	if len(h) != pages.MaxRevisions || h[0].Revision != pages.MaxRevisions+3 || h[0].Current != h[0].Revision {
		t.Errorf("%d revisions, newest %d", len(h), h[0].Revision)
	}
	if _, err := st.DB.Exec(ctx, `UPDATE page_revisions SET content = 'x' WHERE revision = $1`, h[0].Revision); err == nil {
		t.Error("a revision was changed")
	}
	if _, err := st.DB.Exec(ctx, `INSERT INTO pages (space_id, path, revision)
		SELECT id, 'bulk/' || n || '.md', 1 FROM page_spaces, generate_series(2, $2) n WHERE workspace_id = $1`, ws, pages.MaxPages); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Write(ctx, sp, pages.Change{Path: "more.md", Content: "x", Author: "usr_a"}); !errors.Is(err, pages.ErrSpaceFull) {
		t.Errorf("page 501: %v", err)
	}
	if _, err := st.Write(ctx, sp, pages.Change{Path: "a.md", Content: strings.Repeat("x", pages.MaxContent+1), Author: "usr_a"}); !errors.Is(err, pages.ErrTooLarge) {
		t.Errorf("large page: %v", err)
	}
}

func TestSpacesAreApart(t *testing.T) {
	st, ws := testStore(t)
	ctx := t.Context()
	for owner, text := range map[string]string{"": "OF-WORKSPACE", "fac_a": "OF-A", "fac_b": "OF-B"} {
		must(st.Write(ctx, Space(ws, owner), pages.Change{Path: "always/x.md", Content: text, Author: "usr_a"}))(t)
	}
	must(st.Write(ctx, Space(ws+"_other", "fac_a"), pages.Change{Path: "always/x.md", Content: "OF-OTHER", Author: "usr_a"}))(t)
	must(st.Write(ctx, Space(ws+"_other", ""), pages.Change{Path: "secret.md", Content: "OF-OTHER", Author: "usr_a"}))(t)
	b := must(st.Block(ctx, ws, "fac_a"))(t)
	if !strings.Contains(b, "OF-A") || !strings.Contains(b, "OF-WORKSPACE") || strings.Index(b, "OF-A") > strings.Index(b, "OF-WORKSPACE") {
		t.Errorf("prompt lacks a page or the order is wrong:\n%s", b)
	}
	if strings.Contains(b, "OF-B") || strings.Contains(b, "OF-OTHER") || strings.Contains(b, "secret") {
		t.Errorf("prompt has a page of someone else:\n%s", b)
	}
	if _, err := st.Read(ctx, Space(ws, "fac_a"), "secret.md", 0); !errors.Is(err, pages.ErrNotFound) {
		t.Errorf("read of another workspace: %v", err)
	}
}

func TestProposals(t *testing.T) {
	st, ws := testStore(t)
	sp, ctx := Space(ws, "fac_a"), t.Context()
	must(st.Write(ctx, sp, pages.Change{Path: "always/x.md", Content: "OLD", Author: "usr_a"}))(t)
	ask := Proposal{Path: "always/x.md", Base: 1, Content: "PROPOSED", Why: "it is wrong", ProposedBy: "agt_1", RunID: "run_1"}
	p := must(st.Propose(ctx, sp, ask))(t)
	if again := must(st.Propose(ctx, sp, ask))(t); again.ID != p.ID {
		t.Error("the same proposal is stored twice")
	}
	fresh := must(st.Propose(ctx, sp, Proposal{Path: "always/new.md", Content: "PROPOSED TOO", Why: "WHY-TEXT", ProposedBy: "agt_1"}))(t)
	inPrompt := func() string { return must(st.Block(ctx, ws, "fac_a"))(t) }
	if b := inPrompt(); strings.Contains(b, "PROPOSED") || strings.Contains(b, "new.md") || strings.Contains(b, "WHY-TEXT") {
		t.Fatalf("a proposal reached the prompt before approval:\n%s", b)
	}
	if err := st.Refuse(ctx, sp, fresh.ID, "usr_a", "no"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.Approve(ctx, sp, fresh.ID, "usr_a", nil, nil); !errors.Is(err, ErrDecided) {
		t.Errorf("approved after the refusal: %v", err)
	}
	if _, err := st.Approve(ctx, Space(ws, "fac_b"), p.ID, "usr_a", nil, nil); !errors.Is(err, ErrProposalNotFound) {
		t.Errorf("approved through another factory: %v", err)
	}

	// Someone edits the page before the approval.
	must(st.Write(ctx, sp, pages.Change{Path: "always/x.md", Content: "EDITED", Base: 1, Author: "usr_b"}))(t)
	var c *pages.ConflictError
	two, merged := 2, "EDITED and PROPOSED"
	if _, err := st.Approve(ctx, sp, p.ID, "usr_a", nil, nil); !errors.As(err, &c) || c.Current != 2 {
		t.Fatalf("approved on an old base: %v", err)
	}
	if _, err := st.Approve(ctx, sp, p.ID, "usr_a", &two, nil); !errors.As(err, &c) {
		t.Fatalf("a new base without a merged text: %v", err)
	}
	if b := inPrompt(); !strings.Contains(b, "EDITED") || strings.Contains(b, "PROPOSED") {
		t.Fatalf("prompt after the conflict:\n%s", b)
	}
	rev := must(st.Approve(ctx, sp, p.ID, "usr_a", &two, &merged))(t)
	if rev.Revision != 3 || rev.Author != "usr_a" || rev.ProposedBy != "agt_1" {
		t.Errorf("revision %+v", rev)
	}
	if b := inPrompt(); !strings.Contains(b, merged) || strings.Contains(b, "PROPOSED TOO") {
		t.Errorf("prompt after the approval:\n%s", b)
	}
	if left := must(st.Proposals(ctx, sp))(t); len(left) != 0 {
		t.Errorf("still waiting: %+v", left)
	}

	key := "ghp_" + strings.Repeat("a1B2", 9)
	for name, bad := range map[string]Proposal{
		"old base": {Path: "always/x.md", Base: 1, Content: "x", Why: "y"},
		"no why":   {Path: "b.md", Content: "x"},
		"secret":   {Path: "b.md", Content: "token " + key, Why: "y"},
		"escape":   {Path: "../b.md", Content: "x", Why: "y"},
	} {
		if _, err := st.Propose(ctx, sp, bad); err == nil {
			t.Errorf("%s: stored", name)
		}
	}
	for i := range maxPending {
		must(st.Propose(ctx, sp, Proposal{Path: fmt.Sprintf("p%d.md", i), Content: "x", Why: "y"}))(t)
	}
	if _, err := st.Propose(ctx, sp, Proposal{Path: "one-more.md", Content: "x", Why: "y"}); !errors.Is(err, ErrTooManyPending) {
		t.Errorf("no limit: %v", err)
	}
}

func TestBlockIsBounded(t *testing.T) {
	st, ws := testStore(t)
	ctx := t.Context()
	must(st.Write(ctx, Space(ws, "fac_a"), pages.Change{Path: "always/a.md", Content: strings.Repeat("ằ", 5000), Author: "u"}))(t)
	must(st.Write(ctx, Space(ws, ""), pages.Change{Path: "always/b.md", Content: "# Second\nNO-ROOM", Author: "u"}))(t)
	for i := range 60 {
		must(st.Write(ctx, Space(ws, ""), pages.Change{Path: fmt.Sprintf("p%02d.md", i), Content: "# " + strings.Repeat("t", 100), Author: "u"}))(t)
	}
	b := must(st.Block(ctx, ws, "fac_a"))(t)
	if len(b) > maxAlways+maxContents+700 || strings.ToValidUTF8(b, "") != b {
		t.Errorf("%d bytes", len(b))
	}
	for _, want := range []string{"does not fit here", "always/b.md (workspace): Second. NO-ROOM", "more: call the tool"} {
		if !strings.Contains(b, want) {
			t.Errorf("no %q in\n%s", want, b)
		}
	}
}
