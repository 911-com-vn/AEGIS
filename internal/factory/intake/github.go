// Package intake finds work for a factory in its own GitHub repository: a red
// default branch, and issues that somebody on the list of the factory labelled.
//
// It asks GitHub instead of waiting for webhooks, so a gateway on a private
// machine needs no public address. A repository can be public: whatever comes
// from it is data for the agent, and only listed people can start work.
package intake

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/factory/integration"
	"github.com/aegis/aegis/internal/factory/integration/github"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

const (
	maxActive   = 3                  // items of one factory that agents work on
	quietPeriod = 7 * 24 * time.Hour // after a person refused the same failure
	createdBy   = "usr_automation"
)

// Sources is x-aegis.sources of factory.yaml.
type Sources struct {
	CIFailures bool
	IssueLabel string
}

// ParseSources reads where a factory finds work.
func ParseSources(tree *definition.Tree) Sources {
	if tree == nil {
		return Sources{}
	}
	m, _ := tree.Factory.XAegis["sources"].(map[string]any)
	var s Sources
	s.CIFailures, _ = m["ciFailures"].(bool)
	s.IssueLabel, _ = m["issueLabel"].(string)
	return s
}

// Factory is one factory that looks for work.
type Factory struct {
	ID, WorkspaceID, Repo, Branch string
	Sources                       Sources
}

// Item is what is known about an earlier work item of the same origin.
type Item struct {
	State     string
	CreatedAt time.Time
}

// Store answers what the intake has to remember.
type Store interface {
	Factories(ctx context.Context) ([]Factory, error)
	// Newest returns the last work item of a factory with this origin, or nil.
	Newest(ctx context.Context, factoryID, origin string) (*Item, error)
	// Active counts the items that agents work on.
	Active(ctx context.Context, factoryID string) (int, error)
	Settings(ctx context.Context, factoryID string) (publish.Settings, error)
	OpenPRs(ctx context.Context, factoryID string) (int, error)
	// Propose records a finding, and accepts it if the policy of the factory
	// does. dropped says why it is not even a proposal.
	Propose(ctx context.Context, p Proposal, items Creator) (out Proposal, dropped string, err error)
}

// Creator is workitem.Service.
type Creator interface {
	// Create reports true when the item existed already.
	Create(ctx context.Context, in workitem.CreateInput) (wi workitem.WorkItem, replay bool, err error)
}

// Intake polls GitHub for all factories.
type Intake struct {
	Store  Store
	Items  Creator
	GitHub *github.Client
	// Hold, when set, says why new work of a factory could not start now, or "".
	Hold func(ctx context.Context, factoryID, startStage string) string
	// Ledger, when set, records what a policy accepted.
	Ledger workitem.AuditAppender
	// Decision, when enabled, batches security/quality scan findings through
	// Gemini Decision 2 (~170ms) to filter high-confidence false positives.
	Decision *decision.Client
	Now      func() time.Time
}

func (in *Intake) now() time.Time {
	if in.Now != nil {
		return in.Now()
	}
	return time.Now()
}

// Run polls until ctx ends.
func (in *Intake) Run(ctx context.Context, every time.Duration) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := in.Tick(ctx); err != nil && ctx.Err() == nil {
			log.Printf("intake: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Tick looks at every factory once.
func (in *Intake) Tick(ctx context.Context) error {
	factories, err := in.Store.Factories(ctx)
	if err != nil {
		return err
	}
	var errs []error
	for _, f := range factories {
		if err := in.look(ctx, f); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", f.ID, err))
		}
	}
	return errors.Join(errs...)
}

func (in *Intake) look(ctx context.Context, f Factory) error {
	settings, err := in.Store.Settings(ctx, f.ID)
	if err != nil {
		return err
	}
	active, err := in.Store.Active(ctx, f.ID)
	if err != nil {
		return err
	}
	open, err := in.Store.OpenPRs(ctx, f.ID)
	if err != nil {
		return err
	}
	if active >= maxActive || open >= settings.MaxOpenPRs {
		return nil
	}
	if in.Hold != nil {
		if why := in.Hold(ctx, f.ID, ""); why != "" {
			log.Printf("intake: %s takes no new work: %s", f.ID, why)
			return nil
		}
	}
	var errs []error
	if f.Sources.CIFailures {
		created, err := in.brokenBranch(ctx, f)
		errs = append(errs, err)
		if created {
			active++
		}
	}
	if f.Sources.IssueLabel != "" {
		errs = append(errs, in.labelledIssues(ctx, f, settings, maxActive-active))
	}
	return errors.Join(errs...)
}

var (
	failedTest = regexp.MustCompile(`(?m)^\s*(?:--- FAIL: (\S+)|not ok \d+ - (.+?)\s*$|(\S+_test\.go:\d+):|\s*(?:✗|×|FAIL)\s+(\S+\.test\.\S+))`)
	digits     = regexp.MustCompile(`\d+`)
)

// Fingerprint names a failure by what failed, not by when or on which commit.
func Fingerprint(failures []github.Failure) (string, []string) {
	var tests []string
	for _, f := range failures {
		for _, m := range failedTest.FindAllStringSubmatch(f.Log, -1) {
			if strings.Contains(m[0], "# TODO") || strings.Contains(m[0], "# SKIP") {
				continue
			}
			for _, name := range m[1:3] {
				// A subtest fails with its parent.
				if name, _, _ = strings.Cut(name, "/"); name != "" && !slices.Contains(tests, name) {
					tests = append(tests, name)
				}
			}
		}
	}
	slices.Sort(tests)
	parts := slices.Clone(tests)
	if len(parts) == 0 {
		for _, f := range failures {
			parts = append(parts, f.Name, digits.ReplaceAllString(f.Log, "N"))
		}
	}
	sum := sha256.Sum256([]byte(strings.Join(parts, "\x00")))
	return hex.EncodeToString(sum[:8]), tests
}

func (in *Intake) brokenBranch(ctx context.Context, f Factory) (bool, error) {
	head, err := in.GitHub.BranchHead(ctx, f.Repo, f.Branch)
	if err != nil || head == "" {
		return false, err
	}
	state, failures, err := in.GitHub.CheckCI(ctx, f.Repo, head)
	if err != nil || state != "failure" {
		return false, err
	}
	print, tests := Fingerprint(failures)
	origin := "ci:" + print
	last, err := in.Store.Newest(ctx, f.ID, origin)
	if err != nil {
		return false, err
	}
	if last != nil {
		switch last.State {
		case workitem.StateDone:
			// Merged, yet the branch fails the same way again.
		case workitem.StateCancelled, workitem.StateFailed:
			if in.now().Sub(last.CreatedAt) < quietPeriod {
				return false, nil
			}
		default:
			return false, nil
		}
	}
	names := make([]string, 0, len(failures))
	for _, c := range failures {
		names = append(names, c.Name)
	}
	title := "CI fails on " + f.Branch + ": " + strings.Join(names, ", ")
	if len(tests) > 0 {
		title = "CI fails on " + f.Branch + ": " + strings.Join(tests[:min(3, len(tests))], ", ")
	}
	var b strings.Builder
	fmt.Fprintf(&b, "The checks of %s fail at commit %s. Find the cause and fix it. Do not weaken, skip or delete a test; "+
		"if the test itself is wrong, say why.\n\n", f.Branch, head)
	if commits, err := in.sinceGreen(ctx, f, head); err == nil && commits != "" {
		b.WriteString(fence.Wrap("the commits since the checks last passed, newest last", commits) + "\n")
	}
	b.WriteString(fence.Wrap("output of the failed checks", publish.Describe(failures)))
	_, replay, err := in.Items.Create(ctx, workitem.CreateInput{
		FactoryID: f.ID, WorkspaceID: f.WorkspaceID, Source: "automation", CreatedBy: createdBy, ActorType: "system",
		Title: cut(title, 190), Body: b.String(), IdempotencyKey: origin + ":" + head,
		SourceRef: map[string]any{"origin": origin, "repo": f.Repo, "ref": head, "url": "https://github.com/" + f.Repo + "/commit/" + head},
	})
	return err == nil && !replay, err
}

// sinceGreen lists the commits between the last one that passed and head.
func (in *Intake) sinceGreen(ctx context.Context, f Factory, head string) (string, error) {
	green, err := in.GitHub.LastGreen(ctx, f.Repo, f.Branch)
	if err != nil || green == "" || green == head {
		return "", err
	}
	commits, err := in.GitHub.Compare(ctx, f.Repo, green, head)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	for _, c := range commits[max(0, len(commits)-15):] {
		subject, _, _ := strings.Cut(c.Message, "\n")
		fmt.Fprintf(&b, "- %s %s\n", c.SHA[:min(9, len(c.SHA))], cut(subject, 120))
	}
	return b.String(), nil
}

func (in *Intake) labelledIssues(ctx context.Context, f Factory, settings publish.Settings, room int) error {
	if len(settings.Assigners) == 0 {
		return nil
	}
	issues, err := in.GitHub.IssuesLabelled(ctx, f.Repo, f.Sources.IssueLabel)
	if err != nil {
		return err
	}
	var errs []error
	for _, issue := range issues {
		if room <= 0 {
			break
		}
		origin := fmt.Sprintf("issue:%d", issue.Number)
		last, err := in.Store.Newest(ctx, f.ID, origin)
		if err != nil {
			return err
		}
		// Who put the label there decides, not who wrote the issue.
		label, err := in.GitHub.LastLabelling(ctx, f.Repo, issue.Number, f.Sources.IssueLabel)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if label == nil || !publish.Allowed(settings.Assigners, label.Actor) || (last != nil && !label.CreatedAt.After(last.CreatedAt)) {
			continue
		}
		text, _, err := integration.ScrubOutbound(issue.Title + "\n\n" + issue.Body)
		if err != nil {
			text = issue.Title
		}
		if in.Decision != nil && in.Decision.Enabled() {
			if verdict, ok := fence.ScreenSingle(ctx, in.Decision, false, origin, "github_issue", text, 0.85); ok && verdict.Suspected {
				log.Printf("intake: quarantined suspected prompt injection factory=%s %s (inj=%.2f exf=%.2f byp=%.2f conf=%.2f)",
					f.ID, origin, verdict.PromptInjectionProb, verdict.ExfiltrationProb, verdict.PolicyBypassProb, verdict.Confidence)
				if in.Ledger != nil {
					_, _ = in.Ledger.Append(ctx, audit.Event{
						OccurredAt:  in.now().UTC(),
						WorkspaceID: f.WorkspaceID,
						TaskID:      "fac:" + f.ID,
						PrincipalID: createdBy,
						Action:      "intake.injection_suspected",
						Outcome:     "denied",
						Command:     fmt.Sprintf("origin=%s inj=%.2f exf=%.2f byp=%.2f conf=%.2f", origin, verdict.PromptInjectionProb, verdict.ExfiltrationProb, verdict.PolicyBypassProb, verdict.Confidence),
					})
				}
				continue
			}
		}
		_, replay, err := in.Items.Create(ctx, workitem.CreateInput{
			FactoryID: f.ID, WorkspaceID: f.WorkspaceID, Source: "automation", CreatedBy: createdBy, ActorType: "system",
			Title: cut(fmt.Sprintf("#%d %s", issue.Number, issue.Title), 190),
			Body: fmt.Sprintf("%s asked for work on issue #%d. The issue was written by %s.\n\n%s", label.Actor.Login, issue.Number, issue.User.Login,
				fence.Wrap("the issue", cut(text, 12_000))),
			IdempotencyKey: fmt.Sprintf("%s:%d", origin, label.ID),
			SourceRef:      map[string]any{"origin": origin, "repo": f.Repo, "issue": issue.Number, "url": issue.HTMLURL},
		})
		if errs = append(errs, err); err == nil && !replay {
			room--
		}
	}
	return errors.Join(errs...)
}

func cut(s string, limit int) string {
	s = strings.ToValidUTF8(s, "")
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit-3], "") + "…"
}
