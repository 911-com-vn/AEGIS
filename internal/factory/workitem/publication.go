package workitem

import (
	"context"
	"fmt"
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

// PublishDraftPR is the one way a factory publishes: a pull request that a
// person has to mark ready and merge.
const PublishDraftPR = "draft_pr"

// Reasons on the way from a finished blueprint to a merged change.
const (
	ReasonPublishing     = "publishing"
	ReasonAwaitingMerge  = "awaiting_merge"
	ReasonPRRejected     = "pr_rejected"
	ReasonPublishFailed  = "publish_failed"
	reasonUnverified     = "publish_unverified"
	reasonPublishUnwired = "publish_unavailable"
	reasonRevising       = "revising"
)

// PublishSettings is x-aegis.publish of factory.yaml.
type PublishSettings struct {
	Mode string // "" when the factory does not publish
	Base string
}

// Publication is a verified change that waits to become a pull request.
type Publication struct {
	WorkItem  WorkItem
	Repo      string // owner/name
	Base      string
	Branch    string
	Stage     string
	RunID     string
	Summary   string // what the agent says it did
	BaseSHA   string
	CommitSHA string
	TreeSHA   string
	// Forbidden holds the patterns of every stage, to be checked once more.
	Forbidden []string
	Verify    map[string]any
	// The stage that finished after the verified one, usually the review.
	ReviewRunID   string
	ReviewSummary string
	ReviewRounds  int
}

var publishBase = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,99}$`)

// ParsePublishSettings reads how a factory publishes.
func ParsePublishSettings(tree *definition.Tree) PublishSettings {
	if tree == nil {
		return PublishSettings{}
	}
	m, _ := tree.Factory.XAegis["publish"].(map[string]any)
	mode, _ := m["mode"].(string)
	base, _ := m["base"].(string)
	if mode != PublishDraftPR {
		return PublishSettings{}
	}
	if !publishBase.MatchString(base) || strings.Contains(base, "..") {
		base = "main"
	}
	return PublishSettings{Mode: mode, Base: base}
}

// svcFinish ends a blueprint. A factory that publishes is not done until its
// pull request is merged.
func (s *Service) svcFinish(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, decisionID, actorID string) error {
	tree, _ := definition.Parse(snap.Files)
	settings := ParsePublishSettings(tree)
	// A benchmark measures the factory; its work goes nowhere.
	if settings.Mode == "" || wi.Source == "benchmark" {
		return s.svcComplete(ctx, wi, "blueprint_end", actorID, decisionID)
	}
	block := func(reason string) error {
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateBlocked, reason, wi.CurrentStage, decisionID, "system", actorID, nil)
	}
	workspace := svcWorkspace(*wi, tree, "")
	if s.cfg.Publish == nil || workspace == nil {
		return block(reasonPublishUnwired)
	}
	runs, err := s.cfg.Store.ListStageRuns(ctx, wi.ID)
	if err != nil {
		return err
	}
	runs = decidedRuns(runs)
	// The newest verification counts, whatever an older one said.
	var last *StageRun
	var verify map[string]any
	for i := range runs {
		v, _ := runs[i].OutputJSON[verifyOutputKey].(map[string]any)
		if runs[i].Kind != KindStage || runs[i].State != "completed" || runs[i].Purpose == purposeGroupReview || len(v) == 0 {
			continue
		}
		if last == nil || runs[i].CreatedAt.After(last.CreatedAt) {
			last, verify = &runs[i], v
		}
	}
	if last == nil {
		// A scan or a triage changes nothing. But a factory in which no stage
		// is ever checked could not publish anything, and has to say so.
		if checksSomething(c) {
			return s.svcComplete(ctx, wi, "nothing_to_publish", actorID, decisionID)
		}
		return block(reasonUnverified)
	}
	sha := func(k string) string { v, _ := verify[k].(string); return v }
	if passed, _ := verify["passed"].(bool); !passed || !reFullSHA.MatchString(sha("commit_sha")) ||
		!reFullSHA.MatchString(sha("tree_sha")) || !reFullSHA.MatchString(sha("base_sha")) {
		return block(reasonUnverified)
	}
	if n, ok := toInt(verify["files_changed"]); ok && n == 0 {
		return s.svcComplete(ctx, wi, "no_changes", actorID, decisionID)
	}
	repo, _ := workspace["repository"].(string)
	pub := Publication{
		WorkItem: *wi, Repo: repo, Base: settings.Base, Branch: "aegis/" + wi.ID,
		Stage: last.Stage, RunID: last.RunID,
		BaseSHA: sha("base_sha"), CommitSHA: sha("commit_sha"), TreeSHA: sha("tree_sha"),
		Forbidden: forbiddenOfAll(c), Verify: verify,
	}
	pub.Summary, _ = last.OutputJSON["summary"].(string)
	for _, r := range runs {
		if r.Kind != KindStage || r.State != "completed" || r.Purpose == purposeGroupReview || r.Stage == last.Stage {
			continue
		}
		if r.CreatedAt.After(last.CreatedAt) {
			pub.ReviewRunID = r.RunID
			pub.ReviewSummary, _ = r.OutputJSON["summary"].(string)
		}
	}
	for _, r := range runs {
		if r.Kind == KindStage && r.Stage == last.Stage && r.State == "completed" {
			pub.ReviewRounds++
		}
	}
	wi.ActiveStageRunID = ""
	if err := s.svcTransition(ctx, wi, "", StateAwaitingHuman, ReasonPublishing, last.Stage, decisionID, "system", actorID,
		map[string]any{"branch": pub.Branch, "commit_sha": pub.CommitSHA}); err != nil {
		return err
	}
	return s.cfg.Publish(ctx, pub)
}

// decidedRuns leaves one run per Best-of-N stage: the tournament, which has the
// winner's output, under the run ID of the winner, whose node has the change.
func decidedRuns(runs []StageRun) []StageRun {
	winners := tournamentWinners(runs)
	out := make([]StageRun, 0, len(runs))
	for _, r := range runs {
		if r.Purpose == PurposeTournamentAttempt {
			continue
		}
		if w := winners[r.ID]; w != nil {
			r.RunID = w.RunID
		}
		out = append(out, r)
	}
	return out
}

// FinalRun is the run a work item ended with, nil if it had none. After a
// Best-of-N stage it has the output of the winner.
func FinalRun(runs []StageRun) *StageRun {
	runs = decidedRuns(runs)
	if len(runs) == 0 {
		return nil
	}
	return &runs[len(runs)-1]
}

func checksSomething(c *blueprint.Compiled) bool {
	var walk func(stages map[string]blueprint.StageSpec) bool
	walk = func(stages map[string]blueprint.StageSpec) bool {
		for _, st := range stages {
			if BuildVerifyContext(st, WorkItem{}) != nil || (st.Scope != nil && walk(st.Scope.Stages)) {
				return true
			}
		}
		return false
	}
	return walk(c.Stages)
}

func forbiddenOfAll(c *blueprint.Compiled) []string {
	out := []string{}
	var walk func(stages map[string]blueprint.StageSpec)
	walk = func(stages map[string]blueprint.StageSpec) {
		for _, st := range stages {
			out = append(out, st.ForbiddenPaths...)
			if st.Scope != nil {
				walk(st.Scope.Stages)
			}
		}
	}
	if c != nil {
		walk(c.Stages)
	}
	return out
}

// PublicationOpened records the pull request of a work item, which then waits
// for a person.
func (s *Service) PublicationOpened(ctx context.Context, id, branch, headSHA, prURL string) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil {
			return err
		}
		if wi.State != StateAwaitingHuman {
			return nil
		}
		first := wi.Result["pr_url"] != prURL
		wi.Result["pr_url"], wi.Result["branch"], wi.Result["head_sha"] = prURL, branch, headSHA
		if err := s.svcTransition(ctx, &wi, "", StateAwaitingHuman, ReasonAwaitingMerge, wi.CurrentStage, "", "system", "system:publisher",
			map[string]any{"pr_url": prURL, "head_sha": headSHA}); err != nil {
			return err
		}
		if !first {
			return nil
		}
		if _, err := s.svcAppendEvent(ctx, wi.ID, "work_item.handoff", "foreman", "system:foreman", "", "", "", map[string]any{
			"direction": "to_human", "pr_url": prURL, "branch": branch,
		}); err != nil {
			return err
		}
		s.svcAudit(ctx, wi, "system:publisher", "work_item.handoff", "", "ok", "pr="+prURL)
		return nil
	})
}

// PublicationFailed gives up on publishing; a person has to look.
func (s *Service) PublicationFailed(ctx context.Context, id, detail string) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil || wi.State != StateAwaitingHuman {
			return err
		}
		return s.svcTransition(ctx, &wi, "", StateBlocked, ReasonPublishFailed, wi.CurrentStage, "", "system", "system:publisher",
			map[string]any{"error": detail})
	})
}

// PublicationRejected ends a work item whose pull request was closed unmerged.
func (s *Service) PublicationRejected(ctx context.Context, id, by, why string) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil {
			return err
		}
		if wi.State == StateDone || wi.State == StateCancelled || wi.State == StateFailed {
			return nil
		}
		wi.Result["rejected_by"], wi.Result["rejected_reason"] = by, why
		return s.svcTransition(ctx, &wi, "", StateCancelled, ReasonPRRejected, wi.CurrentStage, "", "human", by,
			map[string]any{"rejected_by": by, "rejected_reason": why})
	})
}

// Revise sends a published work item back to the stage that wrote the change.
// It reports false if the item does not wait for its pull request any more.
func (s *Service) Revise(ctx context.Context, id, stage, feedback, actorType, actorID string) (bool, error) {
	revised := false
	err := s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, id)
		if err != nil {
			return err
		}
		if wi.State != StateAwaitingHuman {
			return nil
		}
		compiled, snap, err := s.svcCompile(ctx, wi)
		if err != nil {
			return err
		}
		st, ok := svcScope(compiled, wi).Stages[stage]
		if !ok || st.IsGroup {
			return fmt.Errorf("%w: stage %q", ErrUnknownStage, stage)
		}
		msg, err := s.cfg.Store.AppendMessage(ctx, Message{
			WorkItemID: wi.ID, Role: "user", ActorType: actorType, ActorID: actorID,
			MessageKind: "answer", Body: strings.ToValidUTF8(feedback, ""), CreatedAt: s.cfg.Now().UTC(),
		})
		if err != nil {
			return err
		}
		if err := s.svcTransition(ctx, &wi, "", StateRunning, reasonRevising, stage, "", actorType, actorID, map[string]any{"message_id": msg.ID}); err != nil {
			return err
		}
		revised = true
		return s.svcRunStage(ctx, &wi, st, snap, "", actorID, 1)
	})
	return revised && err == nil, err
}
