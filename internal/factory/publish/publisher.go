package publish

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/workitem"
)

const (
	reviewIntro = "A reviewer asked for changes on the pull request:\n\n"
	ciIntro     = "CI failed on the pull request. Fix the cause; do not weaken or skip a test.\n\n"
	secretIntro = "Publisher DLP rejected a test file before opening the pull request:\n\n"
)

var fenced = regexp.MustCompile(`(?s)<untrusted id="[0-9a-f]+">\n(.*)\n</untrusted id="[0-9a-f]+">`)

// Complaint reads back what the publisher told the agent: whether CI or a
// reviewer sent the change back, and what was said. Other messages are "", "".
func Complaint(message string) (from, said string) {
	if said, ok := strings.CutPrefix(message, reviewIntro); ok {
		return "a reviewer", said
	}
	if rest, ok := strings.CutPrefix(message, ciIntro); ok {
		if m := fenced.FindStringSubmatch(rest); m != nil {
			rest = m[1]
		}
		return "CI", rest
	}
	if said, ok := strings.CutPrefix(message, secretIntro); ok {
		return "publisher DLP", said
	}
	return "", ""
}

const (
	maxAttempts  = 8
	maxRevisions = 2
	feedbackCap  = 3500 // a stage sees at most 4 KiB of one message
	defaultPoll  = 30 * time.Second
)

// Store is what the publisher keeps; PostgresStore in production.
type Store interface {
	Claim(ctx context.Context, limit int) ([]Row, error)
	Save(ctx context.Context, r Row, after time.Duration) error
	OpenPRs(ctx context.Context, factoryID string) (int, error)
	Settings(ctx context.Context, factoryID string) (Settings, error)
}

// Items is the part of workitem.Service that the publisher drives.
type Items interface {
	PublicationOpened(ctx context.Context, id, branch, headSHA, prURL string) error
	PublicationFailed(ctx context.Context, id, detail string) error
	PublicationRejected(ctx context.Context, id, by, why string) error
	Revise(ctx context.Context, id, stage, feedback, actorType, actorID string) (bool, error)
	OnMergeNotification(ctx context.Context, n workitem.MergeNotification) error
}

// Publisher works through the publications that are due.
type Publisher struct {
	Store  Store
	Items  Items
	GitHub *github.Client
	Fetch  Fetcher
	// NodeOf names the node that holds the work of a run.
	NodeOf func(runID string) string
	// Poll is how often a pull request with running checks is looked at; one
	// that only waits for a person is looked at less often. Default 30 s.
	Poll time.Duration
	// Hold, when set, says why a factory may not use an agent now.
	Hold func(ctx context.Context, factoryID string) string
	// OnOpen and OnEnd, when set, hear about a new pull request and its outcome.
	OnOpen func(ctx context.Context, r Row)
	OnEnd  func(ctx context.Context, r Row, by, why string)
	// OnCorrected, when set, hears what a person said was wrong with a change,
	// or changed in it before the merge.
	OnCorrected func(ctx context.Context, r Row, by, what string)
}

// Run ticks until ctx ends.
func (p *Publisher) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := p.Tick(ctx); err != nil && ctx.Err() == nil {
			log.Printf("publish: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick handles every publication that is due.
func (p *Publisher) Tick(ctx context.Context) error {
	rows, err := p.Store.Claim(ctx, 10)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		cctx, cancel := context.WithTimeout(ctx, claimFor-time.Minute)
		if r.State == StatePending {
			err = p.publish(cctx, r)
		} else {
			err = p.follow(cctx, r)
		}
		cancel()
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.WorkItemID, err))
		}
	}
	return errors.Join(errs...)
}

func (p *Publisher) soon() time.Duration {
	if p.Poll > 0 {
		return p.Poll
	}
	return defaultPoll
}

func (p *Publisher) later() time.Duration { return 4 * p.soon() }

func (p *Publisher) publish(ctx context.Context, r Row) error {
	if r.PRNumber == 0 {
		settings, err := p.Store.Settings(ctx, r.FactoryID)
		if err != nil {
			return err
		}
		if n, err := p.Store.OpenPRs(ctx, r.FactoryID); err != nil {
			return err
		} else if n >= settings.MaxOpenPRs {
			r.LastError = fmt.Sprintf("waiting: %d pull requests of this factory are open, and %d is the limit", n, settings.MaxOpenPRs)
			return p.Store.Save(ctx, r, 2*p.later())
		}
	}
	head, pr, err := p.push(ctx, &r)
	if err != nil {
		r.Attempts++
		r.LastError = err.Error()
		log.Printf("publish: %s, attempt %d: %v", r.WorkItemID, r.Attempts, err)
		var sr secretRefusal
		if errors.As(err, &sr) && isTestArtifactPath(sr.path) && r.Revisions < maxRevisions && (p.Hold == nil || p.Hold(ctx, r.FactoryID) == "") {
			feedback := secretIntro + sr.msg + "\n\nReplace any literal credential-shaped test strings (e.g. ghp_..., sk-..., AKIA...) with synthetic non-secret markers (e.g. FAKE_SECRET_MARKER_...) or dynamic concatenation, then re-verify."
			return p.revise(ctx, r, feedback, "system", "system:publisher")
		}
		var never refusal
		if !errors.As(err, &never) && r.Attempts < maxAttempts {
			return p.Store.Save(ctx, r, min(p.soon()<<r.Attempts, 30*time.Minute))
		}
		r.State = StateFailed
		if err := p.Items.PublicationFailed(ctx, r.WorkItemID, r.LastError); err != nil {
			return err
		}
		return p.Store.Save(ctx, r, 0)
	}
	first := r.PRNumber == 0
	r.State, r.Attempts, r.LastError, r.HeadSHA, r.PRNumber, r.PRURL = StateOpen, 0, "", head, pr.Number, pr.HTMLURL
	r.Card.PRNumber = pr.Number
	// The item first: if this fails, the next attempt finds the branch pushed.
	if err := p.Items.PublicationOpened(ctx, r.WorkItemID, r.Branch, head, pr.HTMLURL); err != nil {
		return err
	}
	if err := p.Store.Save(ctx, r, p.soon()); err != nil {
		return err
	}
	if first && p.OnOpen != nil {
		p.OnOpen(ctx, r)
	}
	return nil
}

// push puts the change on its branch and makes sure there is a pull request.
// Every step can be repeated.
func (p *Publisher) push(ctx context.Context, r *Row) (string, *github.PullRequest, error) {
	if r.Branch != "aegis/"+r.WorkItemID {
		return "", nil, refuse("refusing to write to the branch %q", r.Branch)
	}
	if err := r.Card.Validate(); err != nil {
		return "", nil, refuse("the evidence for the pull request is incomplete: %v", err)
	}
	head, err := p.GitHub.BranchHead(ctx, r.Repo, r.Branch)
	if err != nil {
		return "", nil, err
	}
	pushed := ""
	if head != "" {
		if pushed, err = p.GitHub.CommitTree(ctx, r.Repo, head); err != nil {
			return "", nil, err
		}
	}
	if pushed != r.TreeSHA {
		parent := r.BaseSHA
		if head != "" {
			if head != r.HeadSHA {
				return "", nil, refuse("somebody else changed the branch %s", r.Branch)
			}
			parent = head
		}
		commit, err := p.createCommit(ctx, r, parent)
		if err != nil {
			return "", nil, err
		}
		if head == "" {
			err = p.GitHub.CreateBranch(ctx, r.Repo, r.Branch, commit, r.WorkItemID, "")
		} else {
			err = p.GitHub.AdvanceBranch(ctx, r.Repo, r.Branch, commit, r.WorkItemID)
		}
		if err != nil {
			return "", nil, err
		}
		head = commit
	}
	pr, err := p.GitHub.FindPullRequest(ctx, r.Repo, r.Branch)
	if err == nil && pr == nil {
		pr, err = p.GitHub.OpenDraft(ctx, r.Repo, title(*r), r.Branch, r.Base, body(*r), r.WorkItemID)
	}
	return head, pr, err
}

func (p *Publisher) createCommit(ctx context.Context, r *Row, parent string) (string, error) {
	change, err := p.Fetch.Fetch(ctx, p.NodeOf(r.RunID), *r)
	if err != nil {
		return "", err
	}
	if err := checkChange(change, *r); err != nil {
		return "", err
	}
	if err := p.checkSecrets(ctx, change, *r); err != nil {
		return "", err
	}
	baseTree, err := p.GitHub.CommitTree(ctx, r.Repo, r.BaseSHA)
	if errors.Is(err, github.ErrNotFound) {
		return "", refuse("the work started from %s, which is not on GitHub", r.BaseSHA)
	}
	if err != nil {
		return "", err
	}
	r.Files = r.Files[:0]
	entries := make([]github.TreeEntry, 0, len(change.Files))
	for _, f := range change.Files {
		r.Files = append(r.Files, f.Path)
		if f.Deleted {
			entries = append(entries, github.TreeEntry{Path: f.Path})
			continue
		}
		sha, err := p.GitHub.CreateBlob(ctx, r.Repo, f.Content, r.WorkItemID)
		if err != nil {
			return "", err
		}
		if sha != f.SHA {
			return "", refuse("GitHub stored something else for %s", f.Path)
		}
		entries = append(entries, github.TreeEntry{Path: f.Path, Mode: f.Mode, SHA: sha})
	}
	tree, err := p.GitHub.CreateTree(ctx, r.Repo, baseTree, entries, r.WorkItemID)
	if err != nil {
		return "", err
	}
	if tree != r.TreeSHA {
		return "", refuse("the published files would differ from the verified ones")
	}
	return p.GitHub.CreateCommit(ctx, r.Repo, title(*r)+"\n\nAEGIS-Work-Item: "+r.WorkItemID, tree, parent, r.WorkItemID)
}

type secretRefusal struct {
	path string
	msg  string
}

func (e secretRefusal) Error() string { return e.msg }
func (e secretRefusal) Unwrap() error { return refuse("%s", e.msg) }

func isTestArtifactPath(p string) bool {
	low := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	base := low
	if i := strings.LastIndex(low, "/"); i >= 0 {
		base = low[i+1:]
	}
	if strings.HasSuffix(base, "_test.go") ||
		strings.HasSuffix(base, "_test.mjs") ||
		strings.HasSuffix(base, "_test.js") ||
		strings.HasSuffix(base, ".test.mjs") ||
		strings.HasSuffix(base, ".test.js") ||
		strings.HasSuffix(base, ".test.ts") ||
		strings.HasSuffix(base, ".test.tsx") ||
		strings.HasSuffix(base, ".spec.ts") ||
		strings.HasSuffix(base, ".spec.tsx") ||
		strings.HasSuffix(base, ".spec.js") {
		return true
	}
	return strings.Contains(low, "/test-fixtures/") ||
		strings.HasPrefix(low, "test-fixtures/") ||
		strings.Contains(low, "/testdata/") ||
		strings.HasPrefix(low, "testdata/")
}

// checkSecrets refuses credentials that the change adds. Those that the file
// already had, such as samples in a test, are not new.
func (p *Publisher) checkSecrets(ctx context.Context, c Change, r Row) error {
	for _, f := range c.Files {
		found := integration.SecretsIn(string(f.Content))
		if len(found) == 0 {
			continue
		}
		var old []byte
		if !f.Added {
			var err error
			if old, err = p.GitHub.FileContent(ctx, r.Repo, f.Path, r.BaseSHA); err != nil && !errors.Is(err, github.ErrNotFound) {
				return err
			}
		}
		for _, secret := range found {
			if !strings.Contains(string(old), secret) {
				return secretRefusal{
					path: f.Path,
					msg:  fmt.Sprintf("%s contains what looks like a credential", f.Path),
				}
			}
		}
	}
	return nil
}

func title(r Row) string {
	t := strings.Join(strings.Fields(r.Card.Why), " ")
	if runes := []rune(t); len(runes) > 100 {
		t = string(runes[:99]) + "…"
	}
	return t
}

func body(r Row) string {
	closes := ""
	if r.Closes > 0 {
		closes = fmt.Sprintf("\nFixes #%d\n", r.Closes)
	}
	return r.Card.RenderMarkdown() + closes + `
---
Written by an AEGIS agent and checked by the harness. It needs a person to review and merge it.
`
}

// follow looks at an open pull request: whether a person decided, asked for
// changes, or CI found something.
func (p *Publisher) follow(ctx context.Context, r Row) error {
	if r.PRNumber == 0 {
		return p.Store.Save(ctx, r, p.later())
	}
	pr, err := p.GitHub.GetPullRequest(ctx, r.Repo, r.PRNumber)
	if err != nil {
		r.LastError = err.Error()
		return errors.Join(err, p.Store.Save(ctx, r, p.later()))
	}
	r.LastError = ""
	switch {
	case pr.Merged:
		r.State, r.MergeSHA = StateMerged, pr.MergeCommitSHA
		if err := p.Items.OnMergeNotification(ctx, workitem.MergeNotification{
			WorkItemID: r.WorkItemID, WorkspaceID: r.WorkspaceID, FactoryID: r.FactoryID,
			Repo: r.Repo, PRURL: r.PRURL, PRNumber: r.PRNumber, MergeCommitSHA: r.MergeSHA,
		}); err != nil {
			return err
		}
		if r.ChangedByPerson = pr.Head.SHA != r.HeadSHA; r.ChangedByPerson {
			if commits, err := p.GitHub.Compare(ctx, r.Repo, r.HeadSHA, pr.Head.SHA); err == nil {
				var said []string
				for _, c := range commits {
					// Bringing the branch up to date corrects nothing.
					if !strings.HasPrefix(c.Message, "Merge branch ") && !strings.HasPrefix(c.Message, "Merge remote-tracking ") {
						said = append(said, strings.TrimSpace(c.Message))
					}
				}
				r.ChangedByPerson = len(said) > 0
				if r.ChangedByPerson && p.OnCorrected != nil {
					p.OnCorrected(ctx, r, "", "Before the merge a person added: "+strings.Join(said, "; "))
				}
			}
		}
		return p.end(ctx, r, pr.MergedBy.Login, "")
	case pr.State == "closed":
		r.State = StateClosed
		by, why := p.whyClosed(ctx, r)
		r.ClosedReason = why
		if err := p.Items.PublicationRejected(ctx, r.WorkItemID, by, why); err != nil {
			return err
		}
		return p.end(ctx, r, by, why)
	}
	if r.State == StateRevising || pr.Head.SHA != r.HeadSHA {
		// The agent, or a person who pushed to the branch, is at work.
		return p.Store.Save(ctx, r, p.later())
	}

	if p.Hold != nil && r.Revisions < maxRevisions {
		// Look at reviews and CI again when the agent can act on them.
		if why := p.Hold(ctx, r.FactoryID); why != "" {
			r.LastError = "waiting: " + why
			return p.Store.Save(ctx, r, 2*p.later())
		}
	}
	settings, err := p.Store.Settings(ctx, r.FactoryID)
	if err != nil {
		return err
	}
	feedback, by, err := p.requestedChanges(ctx, &r, settings)
	if err != nil {
		return err
	}
	if feedback != "" {
		if p.OnCorrected != nil {
			p.OnCorrected(ctx, r, by, feedback)
		}
		return p.revise(ctx, r, clip(reviewIntro+feedback), "human", "github:"+by)
	}
	if r.CIState == "success" || r.CIState == "failure" {
		return p.Store.Save(ctx, r, p.later())
	}
	state, failures, err := p.GitHub.CheckCI(ctx, r.Repo, r.HeadSHA)
	if err != nil {
		return err
	}
	r.CIState = state
	if state != "failure" {
		return p.Store.Save(ctx, r, p.soon())
	}
	return p.revise(ctx, r, ciIntro+
		fence.Wrap("the output of the failed checks", clip(Describe(failures))), "system", "system:publisher")
}

// end stores the outcome before telling others, who hear of it once.
func (p *Publisher) end(ctx context.Context, r Row, by, why string) error {
	if err := p.Store.Save(ctx, r, 0); err != nil {
		return err
	}
	if p.OnEnd != nil {
		p.OnEnd(ctx, r, by, why)
	}
	return nil
}

func (p *Publisher) revise(ctx context.Context, r Row, feedback, actorType, actorID string) error {
	if r.Revisions >= maxRevisions {
		r.LastError = fmt.Sprintf("revised %d times already; a person has to continue", r.Revisions)
		return p.Store.Save(ctx, r, p.later())
	}
	r.Revisions++
	r.State = StateRevising
	// Saved first, so that the next version, which may come quickly, is not
	// overwritten and a crash does not revise twice.
	if err := p.Store.Save(ctx, r, p.later()); err != nil {
		return err
	}
	ok, err := p.Items.Revise(ctx, r.WorkItemID, r.Stage, feedback, actorType, actorID)
	if ok && err == nil {
		return nil
	}
	if err != nil {
		r.LastError = err.Error()
	}
	r.State = StateOpen
	return errors.Join(err, p.Store.Save(ctx, r, p.later()))
}

// requestedChanges returns what allowed reviewers asked for since last time.
func (p *Publisher) requestedChanges(ctx context.Context, r *Row, settings Settings) (string, string, error) {
	reviews, err := p.GitHub.Reviews(ctx, r.Repo, r.PRNumber)
	if err != nil {
		return "", "", err
	}
	var parts []string
	by := ""
	wanted := map[int64]bool{}
	for _, v := range reviews {
		if v.ID <= r.SeenReviewID {
			continue
		}
		r.SeenReviewID = v.ID
		if v.State != "CHANGES_REQUESTED" || !Allowed(settings.Reviewers, v.User) {
			continue
		}
		wanted[v.ID], by = true, v.User.Login
		if s := strings.TrimSpace(v.Body); s != "" {
			parts = append(parts, s)
		}
	}
	if len(wanted) == 0 {
		return "", "", nil
	}
	comments, err := p.GitHub.ReviewComments(ctx, r.Repo, r.PRNumber)
	if err != nil {
		return "", "", err
	}
	for _, c := range comments {
		if wanted[c.ReviewID] {
			parts = append(parts, fmt.Sprintf("%s:%d: %s", c.Path, c.Line, strings.TrimSpace(c.Body)))
		}
	}
	if len(parts) == 0 {
		parts = []string{"(no text)"}
	}
	return strings.Join(parts, "\n\n"), by, nil
}

func (p *Publisher) whyClosed(ctx context.Context, r Row) (by, why string) {
	by, err := p.GitHub.ClosedBy(ctx, r.Repo, r.PRNumber)
	if err != nil || by == "" {
		return "", ""
	}
	comments, err := p.GitHub.IssueComments(ctx, r.Repo, r.PRNumber)
	if err != nil {
		return by, ""
	}
	for _, c := range slices.Backward(comments) {
		if c.User.Login == by {
			return by, clip(strings.TrimSpace(c.Body))
		}
	}
	return by, ""
}

// Allowed reports whether a GitHub account is on a list. Bots never are.
func Allowed(list []string, who github.Actor) bool {
	return who.Type != "Bot" && slices.ContainsFunc(list, func(s string) bool { return strings.EqualFold(s, who.Login) })
}

func clip(s string) string {
	if len(s) <= feedbackCap {
		return s
	}
	return strings.ToValidUTF8(s[:feedbackCap], "") + "\n(cut)"
}

// Describe renders failed checks for an agent, without credentials.
func Describe(failures []github.Failure) string {
	var b strings.Builder
	for _, f := range failures {
		fmt.Fprintf(&b, "Check %q failed:\n%s\n", f.Name, f.Log)
	}
	clean, _, err := integration.ScrubOutbound(b.String())
	if err != nil {
		return "(the output is left out: it contains a credential)"
	}
	return clean
}
