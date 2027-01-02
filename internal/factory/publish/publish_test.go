package publish

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/workitem"
)

var shaBase, shaCommit, shaTree = strings.Repeat("a", 40), strings.Repeat("b", 40), strings.Repeat("c", 40)

func row() Row {
	return Row{
		WorkItemID: "wi_1", Repo: "acme/demo", Base: "main", Branch: "aegis/wi_1", Stage: "fix", RunID: "run_1",
		BaseSHA: shaBase, CommitSHA: shaCommit, TreeSHA: shaTree, State: StatePending, Forbidden: []string{".github/**", "db/migrations/**", "*.lock"},
		Card: integration.PREvidenceCard{Why: "Fix it", Proof: integration.PREvidenceProof{Mode: "regression", Passed: true}, RiskLevel: "low", UndoPlan: "Revert the commit that merges it."},
	}
}

func file(path, content string) File {
	return File{Path: path, Mode: "100644", SHA: blobSHA([]byte(content)), Content: []byte(content)}
}

func change(files ...File) Change {
	return Change{Base: shaBase, Commit: shaCommit, Tree: shaTree, Files: files}
}

func TestCheckChange(t *testing.T) {
	// As git hash-object prints it.
	if got := blobSHA([]byte("hello\n")); got != "ce013625030ba8dba906f756967f9e9ca394464a" {
		t.Fatalf("blobSHA = %s", got)
	}
	ok := file("internal/a.go", "x")
	if err := checkChange(change(ok, File{Path: "old", Deleted: true}), row()); err != nil {
		t.Fatal(err)
	}
	link, tampered, big := ok, ok, file("big", strings.Repeat("x", maxBytes))
	link.Mode, tampered.Content = "120000", []byte("y")
	many := make([]File, maxFiles+1)
	for i := range many {
		many[i] = file(fmt.Sprint("f", i), "")
	}
	other := change(ok)
	other.Tree = shaBase
	for name, c := range map[string]Change{
		"another commit": other, "empty": change(), "too many": change(many...), "too big": change(big, ok),
		"link": change(link), "hash": change(tampered),
		"protected": change(file(".github/workflows/ci.yml", "x")), "protected, deleted": change(File{Path: "db/migrations/0001_a.sql", Deleted: true}),
		"protected at the root": change(file("a.lock", "x")),
		"absolute":              change(file("/etc/passwd", "x")), "up": change(file("a/../../b", "x")), "git": change(file("a/.GIT/config", "x")),
		"backslash": change(file(`a\b`, "x")), "newline": change(file("a\nb", "x")),
	} {
		var never refusal
		if err := checkChange(c, row()); !errors.As(err, &never) {
			t.Errorf("%s: err = %v, want a refusal", name, err)
		}
	}
	if err := checkChange(change(file("sub/a.lock", "x")), row()); err != nil {
		t.Errorf("* must not cross directories: %v", err)
	}
	bad := row()
	bad.Forbidden = []string{"/abs"}
	if checkChange(change(ok), bad) == nil {
		t.Error("a pattern that cannot be used must not be ignored")
	}
}

type memStore struct {
	rows     []Row
	open     int
	settings Settings
	after    time.Duration
}

func (m *memStore) Claim(context.Context, int) ([]Row, error) { return slices.Clone(m.rows), nil }
func (m *memStore) Save(_ context.Context, r Row, after time.Duration) error {
	m.rows, m.after = []Row{r}, after
	return nil
}
func (m *memStore) OpenPRs(context.Context, string) (int, error)       { return m.open, nil }
func (m *memStore) Settings(context.Context, string) (Settings, error) { return m.settings, nil }

type items struct{ calls []string }

func (i *items) PublicationOpened(_ context.Context, id, _, _, url string) error {
	i.calls = append(i.calls, "opened "+url)
	return nil
}
func (i *items) PublicationFailed(_ context.Context, _, detail string) error {
	i.calls = append(i.calls, "failed "+detail)
	return nil
}
func (i *items) PublicationRejected(context.Context, string, string, string) error { return nil }
func (i *items) Revise(_ context.Context, _, _, feedback, _, _ string) (bool, error) {
	i.calls = append(i.calls, "revise "+feedback)
	return true, nil
}
func (i *items) OnMergeNotification(context.Context, workitem.MergeNotification) error { return nil }

type fetcher struct {
	c   Change
	err error
}

func (f fetcher) Fetch(context.Context, string, Row) (Change, error) { return f.c, f.err }

// api answers GitHub calls from a table of "METHOD path" and records them.
type api struct {
	answers map[string]any
	calls   []string
}

func (a *api) Do(req *http.Request) (*http.Response, error) {
	key := req.Method + " " + strings.TrimPrefix(req.URL.Path, "/repos/acme/demo")
	a.calls = append(a.calls, key)
	v, ok := a.answers[key]
	status := http.StatusOK
	if !ok {
		status, v = http.StatusNotFound, map[string]any{}
	}
	if n, isStatus := v.(int); isStatus {
		status, v = n, map[string]any{}
	}
	var raw []byte
	if s, isText := v.(string); isText {
		raw = []byte(s)
	} else {
		raw, _ = json.Marshal(v)
	}
	return &http.Response{StatusCode: status, Body: io.NopCloser(bytes.NewReader(raw)), Header: http.Header{}}, nil
}

func newPublisher(r Row, c Change, answers map[string]any) (*Publisher, *memStore, *items, *api) {
	st, it, gh := &memStore{rows: []Row{r}, settings: Settings{MaxOpenPRs: 5}}, &items{}, &api{answers: answers}
	return &Publisher{
		Store: st, Items: it, Fetch: fetcher{c: c}, NodeOf: func(string) string { return "node" },
		GitHub: &github.Client{BaseURL: "https://api.github.com", Token: "t", Transport: gh},
	}, st, it, gh
}

func githubFor(files ...File) map[string]any {
	a := map[string]any{
		"GET /git/commits/" + shaBase: map[string]any{"tree": map[string]any{"sha": shaBase}},
		"POST /git/trees":             map[string]any{"sha": shaTree},
		"POST /git/commits":           map[string]any{"sha": strings.Repeat("d", 40)},
		"POST /git/refs":              map[string]any{},
		"GET /pulls":                  []any{},
		"POST /pulls":                 map[string]any{"number": 7, "html_url": "https://github.com/acme/demo/pull/7"},
	}
	for _, f := range files {
		a["POST /git/blobs"] = map[string]any{"sha": f.SHA}
	}
	return a
}

func TestPublishOpensADraft(t *testing.T) {
	f := file("a.go", "x")
	p, st, it, gh := newPublisher(row(), change(f), githubFor(f))
	if err := p.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	r := st.rows[0]
	if r.State != StateOpen || r.PRNumber != 7 || r.HeadSHA != strings.Repeat("d", 40) || !slices.Equal(it.calls, []string{"opened https://github.com/acme/demo/pull/7"}) {
		t.Fatalf("row = %+v, items = %v", r, it.calls)
	}
	for _, c := range gh.calls {
		if strings.Contains(c, "merge") || strings.HasPrefix(c, "DELETE") {
			t.Errorf("unexpected call %s", c)
		}
	}
}

func TestPublishRefusesForGood(t *testing.T) {
	f := file("a.go", "x")
	secret := file("a.go", "key = \"sk-ant-"+strings.Repeat("Ab1", 12)+"\"")
	cases := map[string]struct {
		row    func(*Row)
		change Change
		gh     func(map[string]any)
		want   string
	}{
		"credential":     {change: change(secret), want: "credential"},
		"protected file": {change: change(file(".github/x", "x")), want: "protected"},
		"other tree":     {change: change(f), gh: func(a map[string]any) { a["POST /git/trees"] = map[string]any{"sha": shaBase} }, want: "differ"},
		"other blob":     {change: change(f), gh: func(a map[string]any) { a["POST /git/blobs"] = map[string]any{"sha": shaBase} }, want: "something else"},
		"base unknown":   {change: change(f), gh: func(a map[string]any) { delete(a, "GET /git/commits/"+shaBase) }, want: "not on GitHub"},
		"unproven":       {row: func(r *Row) { r.Card.Proof.Passed = false }, change: change(f), want: "evidence"},
		"another branch": {row: func(r *Row) { r.Branch = "main" }, change: change(f), want: "refusing to write"},
		"branch of someone": {change: change(f), gh: func(a map[string]any) {
			a["GET /git/ref/heads/aegis/wi_1"] = map[string]any{"object": map[string]any{"sha": shaBase}}
		}, want: "somebody else"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			r, answers := row(), githubFor(f)
			if tc.row != nil {
				tc.row(&r)
			}
			if tc.gh != nil {
				tc.gh(answers)
			}
			p, st, it, gh := newPublisher(r, tc.change, answers)
			if err := p.Tick(t.Context()); err != nil {
				t.Fatal(err)
			}
			if st.rows[0].State != StateFailed || !strings.Contains(st.rows[0].LastError, tc.want) || len(it.calls) != 1 || !strings.HasPrefix(it.calls[0], "failed") {
				t.Fatalf("row = %+v, items = %v", st.rows[0], it.calls)
			}
			for _, c := range gh.calls {
				if c == "POST /git/refs" || c == "POST /pulls" {
					t.Errorf("%s after a refusal", c)
				}
			}
		})
	}
}

func TestCredentialThatWasThereBeforeIsNotNew(t *testing.T) {
	sample := "sk-ant-" + strings.Repeat("Ab1", 12)
	f := file("a_test.go", sample+" changed")
	answers := githubFor(f)
	answers["GET /contents/a_test.go"] = map[string]any{"encoding": "base64", "content": base64.StdEncoding.EncodeToString([]byte(sample))}
	p, st, _, _ := newPublisher(row(), change(f), answers)
	if err := p.Tick(t.Context()); err != nil || st.rows[0].State != StateOpen {
		t.Fatalf("err = %v, row = %+v", err, st.rows[0])
	}
}

func TestPublishAutoRevisesCredentialInTestFile(t *testing.T) {
	dummy := "ghp_" + strings.Repeat("Ab12", 9)
	f := file("node-daemon/test-fixtures/readonly_shell_policy_test.mjs", "const secret = '"+dummy+"';")
	p, st, it, gh := newPublisher(row(), change(f), githubFor(f))
	if err := p.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st.rows[0].State != StateRevising || st.rows[0].Revisions != 1 {
		t.Fatalf("expected auto-revise on test-file credential, got row = %+v", st.rows[0])
	}
	if len(it.calls) != 1 || !strings.HasPrefix(it.calls[0], "revise ") {
		t.Fatalf("expected revise call, got items = %v", it.calls)
	}
	from, said := Complaint(strings.TrimPrefix(it.calls[0], "revise "))
	if from != "publisher DLP" || !strings.Contains(said, "readonly_shell_policy_test.mjs") {
		t.Fatalf("Complaint = %q, %q", from, said)
	}
	for _, c := range gh.calls {
		if c == "POST /git/refs" || c == "POST /pulls" {
			t.Errorf("%s after DLP auto-revise", c)
		}
	}
	// Once revisions are exhausted, fail closed into StateFailed.
	r := row()
	r.Revisions = maxRevisions
	p2, st2, it2, _ := newPublisher(r, change(f), githubFor(f))
	if err := p2.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if st2.rows[0].State != StateFailed || len(it2.calls) != 1 || !strings.HasPrefix(it2.calls[0], "failed") {
		t.Fatalf("expected fail-closed after maxRevisions, got row = %+v, items = %v", st2.rows[0], it2.calls)
	}
}

func TestPublishTriesAgainThenGivesUp(t *testing.T) {
	f := file("a.go", "x")
	answers := githubFor(f)
	answers["POST /git/trees"] = http.StatusBadGateway
	p, st, it, _ := newPublisher(row(), change(f), answers)
	for i := 1; i < maxAttempts; i++ {
		if err := p.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if st.rows[0].State != StatePending || st.after < p.soon() || len(it.calls) > 0 {
			t.Fatalf("attempt %d: %+v after %v", i, st.rows[0], st.after)
		}
	}
	_ = p.Tick(t.Context())
	if st.rows[0].State != StateFailed || len(it.calls) != 1 {
		t.Fatalf("row = %+v, items = %v", st.rows[0], it.calls)
	}
}

func TestPublishResumesAfterACrash(t *testing.T) {
	// The branch and the pull request exist, but nobody wrote that down.
	head := strings.Repeat("d", 40)
	answers := map[string]any{
		"GET /git/ref/heads/aegis/wi_1": map[string]any{"object": map[string]any{"sha": head}},
		"GET /git/commits/" + head:      map[string]any{"tree": map[string]any{"sha": shaTree}},
		"GET /pulls":                    []any{map[string]any{"number": 7, "html_url": "u"}},
	}
	p, st, _, gh := newPublisher(row(), Change{}, answers)
	if err := p.Tick(t.Context()); err != nil || st.rows[0].PRNumber != 7 {
		t.Fatalf("err = %v, row = %+v", err, st.rows[0])
	}
	for _, c := range gh.calls {
		if strings.HasPrefix(c, "POST") {
			t.Errorf("did %s again", c)
		}
	}
}

func TestLimitOnOpenPullRequests(t *testing.T) {
	f := file("a.go", "x")
	p, st, _, gh := newPublisher(row(), change(f), githubFor(f))
	st.open = 5
	if err := p.Tick(t.Context()); err != nil || st.rows[0].State != StatePending || len(gh.calls) != 0 {
		t.Fatalf("err = %v, row = %+v, calls = %v", err, st.rows[0], gh.calls)
	}
}

func openRow() Row {
	r := row()
	r.State, r.PRNumber, r.HeadSHA = StateOpen, 7, shaCommit
	return r
}

func githubWith(checks ...any) map[string]any {
	return map[string]any{
		"GET /pulls/7":         map[string]any{"state": "open", "head": map[string]any{"sha": shaCommit}},
		"GET /pulls/7/reviews": []any{},
		"GET /commits/" + shaCommit + "/check-runs": map[string]any{"check_runs": checks},
		"GET /check-runs/1/annotations":             []any{},
		"GET /actions/jobs/1/logs":                  "line\n--- FAIL: TestX\n",
	}
}

func check(conclusion string) map[string]any {
	return map[string]any{"id": 1, "name": "tests", "status": "completed", "conclusion": conclusion, "app": map[string]any{"slug": "github-actions"}}
}

func TestFollowCI(t *testing.T) {
	p, st, it, _ := newPublisher(openRow(), Change{}, githubWith(check("failure")))
	if err := p.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if r := st.rows[0]; r.State != StateRevising || r.Revisions != 1 || len(it.calls) != 1 || !strings.Contains(it.calls[0], "--- FAIL: TestX") {
		t.Fatalf("row = %+v, items = %v", r, it.calls)
	}

	// A job that GitHub did not start says nothing about the change.
	answers := githubWith(check("failure"))
	answers["GET /check-runs/1/annotations"] = []any{map[string]any{"message": "The job was not started because recent account payments have failed"}}
	p, st, it, _ = newPublisher(openRow(), Change{}, answers)
	if err := p.Tick(t.Context()); err != nil || st.rows[0].State != StateOpen || st.rows[0].CIState != "blocked" || len(it.calls) != 0 {
		t.Fatalf("err = %v, row = %+v, items = %v", err, st.rows[0], it.calls)
	}

	// Enough is enough.
	r := openRow()
	r.Revisions = maxRevisions
	p, st, it, _ = newPublisher(r, Change{}, githubWith(check("failure")))
	if err := p.Tick(t.Context()); err != nil || st.rows[0].State != StateOpen || len(it.calls) != 0 {
		t.Fatalf("err = %v, row = %+v, items = %v", err, st.rows[0], it.calls)
	}

	// Not while a person works on the branch, nor over the daily limit.
	answers = githubWith(check("failure"))
	answers["GET /pulls/7"] = map[string]any{"state": "open", "head": map[string]any{"sha": shaBase}}
	p, _, it, _ = newPublisher(openRow(), Change{}, answers)
	if err := p.Tick(t.Context()); err != nil || len(it.calls) != 0 {
		t.Fatalf("err = %v, items = %v", err, it.calls)
	}
	p, st, it, _ = newPublisher(openRow(), Change{}, githubWith(check("failure")))
	p.Hold = func(context.Context, string) string { return "limit" }
	if err := p.Tick(t.Context()); err != nil || len(it.calls) != 0 || !strings.Contains(st.rows[0].LastError, "limit") {
		t.Fatalf("err = %v, items = %v", err, it.calls)
	}
}

func TestOnlyListedPeopleAreHeard(t *testing.T) {
	for _, tc := range []struct {
		who  github.Actor
		list []string
		want bool
	}{
		{github.Actor{Login: "Owner", Type: "User"}, []string{"owner"}, true},
		{github.Actor{Login: "other", Type: "User"}, []string{"owner"}, false},
		{github.Actor{Login: "owner", Type: "Bot"}, []string{"owner"}, false},
		{github.Actor{Login: "owner", Type: "User"}, nil, false},
	} {
		if got := Allowed(tc.list, tc.who); got != tc.want {
			t.Errorf("Allowed(%v, %v) = %v", tc.list, tc.who, got)
		}
	}
}

func TestWhoFinishedAMergedChange(t *testing.T) {
	for _, tc := range []struct {
		message string
		want    bool
	}{{"", false}, {"Merge branch 'main' into x", false}, {"Fix the total", true}} {
		answers := githubWith()
		head := shaCommit
		if tc.message != "" {
			head = strings.Repeat("e", 40)
			answers["GET /compare/"+shaCommit+"..."+head] = map[string]any{"commits": []any{map[string]any{"sha": head, "commit": map[string]any{"message": tc.message}}}}
		}
		answers["GET /pulls/7"] = map[string]any{"state": "closed", "merged": true, "head": map[string]any{"sha": head}}
		p, st, _, _ := newPublisher(openRow(), Change{}, answers)
		if err := p.Tick(t.Context()); err != nil || st.rows[0].State != StateMerged || st.rows[0].ChangedByPerson != tc.want {
			t.Fatalf("%q: err = %v, row = %+v", tc.message, err, st.rows[0])
		}
	}
	// What the agent is told can be read back.
	p, _, it, _ := newPublisher(openRow(), Change{}, githubWith(check("failure")))
	if err := p.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	from, said := Complaint(strings.TrimPrefix(it.calls[0], "revise "))
	if from != "CI" || !strings.Contains(said, "--- FAIL: TestX") || strings.Contains(said, "untrusted") {
		t.Fatalf("%q %q", from, said)
	}
	if from, _ := Complaint("Up."); from != "" {
		t.Fatal(from)
	}
}
