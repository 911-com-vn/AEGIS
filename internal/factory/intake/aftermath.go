package intake

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/publish"
)

// watchFor is how long a merged change is watched.
const watchFor = 24 * time.Hour

// What became of a merged change.
const (
	Clean     = "clean"
	Reverted  = "reverted"
	BrokeMain = "broke_main"
	NoData    = "no_data" // CI said nothing, which is not the same as clean
)

// Merges is the part of publish.PostgresStore that the watch needs.
type Merges interface {
	Merged(ctx context.Context) ([]publish.Row, error)
	SetAftermath(ctx context.Context, workItemID, aftermath string) (bool, error)
}

// Aftermath watches merged changes: whether somebody reverts them, and whether
// CI of the branch breaks with them.
type Aftermath struct {
	Store  Merges
	GitHub *github.Client
	// OnEnd, when set, hears the outcome once, with the message of a revert.
	OnEnd func(ctx context.Context, r publish.Row, outcome, why string)
	Now   func() time.Time
}

// Tick looks at every merged change once.
func (a *Aftermath) Tick(ctx context.Context) error {
	rows, err := a.Store.Merged(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, r := range rows {
		if err := a.look(ctx, r); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", r.WorkItemID, err))
		}
	}
	return errors.Join(errs...)
}

func (a *Aftermath) look(ctx context.Context, r publish.Row) error {
	if r.EndedAt == nil || r.MergeSHA == "" {
		return nil
	}
	commits, err := a.GitHub.CommitsSince(ctx, r.Repo, r.Base, r.EndedAt.Add(-time.Minute))
	if err != nil {
		return err
	}
	for _, c := range commits {
		if c.SHA != r.MergeSHA && reverts(c.Message, r) {
			return a.end(ctx, r, Reverted, c.Message)
		}
	}
	state, _, err := a.GitHub.CheckCI(ctx, r.Repo, r.MergeSHA)
	if err != nil {
		return err
	}
	if state == "failure" {
		// Only if it was fine before.
		parent, err := a.GitHub.FirstParent(ctx, r.Repo, r.MergeSHA)
		if err != nil {
			return err
		}
		before, _, err := a.GitHub.CheckCI(ctx, r.Repo, parent)
		if err != nil {
			return err
		}
		if before == "success" {
			return a.end(ctx, r, BrokeMain, a.openRevert(ctx, r, parent))
		}
	}
	now := time.Now
	if a.Now != nil {
		now = a.Now
	}
	if now().Sub(*r.EndedAt) < watchFor {
		return nil
	}
	if state == "success" {
		return a.end(ctx, r, Clean, "")
	}
	return a.end(ctx, r, NoData, "")
}

func (a *Aftermath) end(ctx context.Context, r publish.Row, outcome, why string) error {
	first, err := a.Store.SetAftermath(ctx, r.WorkItemID, outcome)
	if err == nil && first && a.OnEnd != nil {
		a.OnEnd(ctx, r, outcome, why)
	}
	return err
}

// openRevert offers a way back as a draft, while nothing came after the change;
// later, taking its files back could undo the work of others. It returns the
// address of the pull request, or why there is none.
func (a *Aftermath) openRevert(ctx context.Context, r publish.Row, parent string) string {
	head, err := a.GitHub.BranchHead(ctx, r.Repo, r.Base)
	if err != nil || head != r.MergeSHA {
		return "no revert was prepared, because the branch has moved on"
	}
	branch := fmt.Sprintf("aegis/revert-%d", r.PRNumber)
	pr, err := func() (*github.PullRequest, error) {
		if have, err := a.GitHub.BranchHead(ctx, r.Repo, branch); err != nil || have != "" {
			return nil, errors.Join(err, errors.New("the branch "+branch+" exists already"))
		}
		tree, err := a.GitHub.CommitTree(ctx, r.Repo, parent)
		if err != nil {
			return nil, err
		}
		title := fmt.Sprintf("Revert #%d: %s", r.PRNumber, r.Card.Why)
		commit, err := a.GitHub.CreateCommit(ctx, r.Repo, fmt.Sprintf("%s\n\nThis reverts commit %s.", title, r.MergeSHA), tree, r.MergeSHA, r.WorkItemID)
		if err != nil {
			return nil, err
		}
		if err := a.GitHub.CreateBranch(ctx, r.Repo, branch, commit, r.WorkItemID, ""); err != nil {
			return nil, err
		}
		return a.GitHub.OpenDraft(ctx, r.Repo, title, branch, r.Base,
			fmt.Sprintf("The checks of `%s` fail since #%d was merged, and passed before it. This draft takes the change back. Merge it if a repair takes too long; close it otherwise.\n", r.Base, r.PRNumber), r.WorkItemID)
	}()
	if err != nil {
		return "no revert was prepared: " + err.Error()
	}
	return pr.HTMLURL
}

// reverts knows the messages of `git revert` and of GitHub's button.
func reverts(message string, r publish.Row) bool {
	if strings.Contains(message, "This reverts commit "+r.MergeSHA) {
		return true
	}
	return strings.HasPrefix(strings.ToLower(message), "revert") &&
		(strings.Contains(message, fmt.Sprintf("%s#%d", r.Repo, r.PRNumber)) || strings.Contains(message, fmt.Sprintf("(#%d)", r.PRNumber)))
}
