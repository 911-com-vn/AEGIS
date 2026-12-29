package workitem

import (
	"context"
	"fmt"
	"log"
	"math"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	// PurposeTournament marks a synthetic parent stage_run coordinating Best-of-N
	// isolated attempt branches (F16-Δ15).
	PurposeTournament = "tournament"
	// PurposeTournamentAttempt marks a child stage_run inside a Best-of-N tournament.
	PurposeTournamentAttempt = "tournament_attempt"
	// EvidenceTournamentSelect records the deterministic mechanical winner choice.
	EvidenceTournamentSelect = "tournament_select"
)

// TournamentScore captures the objective metrics for one Best-of-N attempt.
type TournamentScore struct {
	StageRunID  string `json:"stage_run_id"`
	Branch      string `json:"branch"`
	State       string `json:"state"`
	Passed      bool   `json:"passed"`
	ExitCode    int    `json:"exit_code"`
	DiffAdded   int    `json:"diff_added"`
	DiffDeleted int    `json:"diff_deleted"`
	RuntimeMS   int    `json:"runtime_ms"`
}

// ShouldRunTournament returns N (2..3) when Best-of-N tournament is active for
// this stage and work item, or 1 for a normal single run.
func ShouldRunTournament(spec blueprint.StageSpec, wi WorkItem) int {
	if spec.BestOf <= 1 {
		return 1
	}
	n := spec.BestOf
	if n > 3 {
		n = 3
	}
	if spec.BestOfWhenComplexity != "" {
		want := strings.ToLower(strings.TrimSpace(spec.BestOfWhenComplexity))
		wiComp := ""
		if v, ok := wi.SourceRef["complexity"].(string); ok {
			wiComp = strings.ToLower(strings.TrimSpace(v))
		}
		if wiComp == "" {
			wiComp = strings.ToLower(strings.TrimSpace(spec.Complexity))
		}
		if wiComp != want {
			return 1
		}
	}
	return n
}

// TournamentPromptForAttempt augments the stage prompt so attempts 2..N explore
// genuinely distinct approaches instead of duplicating attempt 1.
func TournamentPromptForAttempt(basePrompt string, idx, total int) string {
	base := strings.TrimRight(basePrompt, "\n")
	if idx <= 1 {
		return fmt.Sprintf("%s\n\n[Best-of-%d · Attempt 1/%d] Implement the cleanest straightforward approach that satisfies the outcome, constraints, and verification.", base, total, total)
	}
	return fmt.Sprintf(
		"%s\n\n[Best-of-%d · Attempt %d/%d] Attempt 1 is taking the most obvious approach. Take a genuinely different approach (different algorithm, data flow, or a smaller change) that satisfies the exact same outcome, constraints, and verification. State your chosen approach in your final summary.",
		base, total, idx, total,
	)
}

// SelectTournamentWinner chooses the single winning attempt purely mechanically
// (zero LLM judge, F16-Δ15):
//  1. Must be completed AND verify.passed == true (red attempts are eliminated).
//  2. Lowest diff_added (insertions — anti-slop signal).
//  3. Lowest verify.runtime_ms (faster test suite breaks ties).
//  4. Lexicographically smallest Branch name (deterministic final tie-breaker).
func SelectTournamentWinner(children []StageRun) (*StageRun, []TournamentScore) {
	scores := make([]TournamentScore, 0, len(children))
	var eligible []int
	for i, r := range children {
		merged := MergeTrustedOutputs(r.OutputText, r.OutputJSON)
		sc := TournamentScore{
			StageRunID: r.ID,
			Branch:     r.Branch,
			State:      r.State,
			ExitCode:   -1,
			DiffAdded:  math.MaxInt32,
			RuntimeMS:  math.MaxInt32,
		}
		if p, ok := merged["verify.passed"].(bool); ok {
			sc.Passed = p
		}
		if v, ok := merged["verify.exit_code"].(int); ok {
			sc.ExitCode = v
		}
		if v, ok := merged["verify.diff_added"].(int); ok {
			sc.DiffAdded = v
		}
		if v, ok := merged["verify.diff_deleted"].(int); ok {
			sc.DiffDeleted = v
		}
		if v, ok := merged["verify.runtime_ms"].(int); ok {
			sc.RuntimeMS = v
		}
		scores = append(scores, sc)
		if r.State == "completed" && sc.Passed {
			eligible = append(eligible, i)
		}
	}
	sort.SliceStable(eligible, func(a, b int) bool {
		sa, sb := scores[eligible[a]], scores[eligible[b]]
		if sa.DiffAdded != sb.DiffAdded {
			return sa.DiffAdded < sb.DiffAdded
		}
		if sa.RuntimeMS != sb.RuntimeMS {
			return sa.RuntimeMS < sb.RuntimeMS
		}
		return sa.Branch < sb.Branch
	})
	if len(eligible) == 0 {
		return nil, scores
	}
	win := children[eligible[0]]
	return &win, scores
}

func tournamentAttempts(runs []StageRun, parentID string) []StageRun {
	var out []StageRun
	for _, r := range runs {
		if r.SubjectStageRunID == parentID && r.Purpose == PurposeTournamentAttempt {
			out = append(out, r)
		}
	}
	return out
}

// tournamentWinners returns the chosen attempt of each finished Best-of-N
// stage, by the ID of its parent run.
func tournamentWinners(runs []StageRun) map[string]*StageRun {
	out := map[string]*StageRun{}
	for _, r := range runs {
		if r.Purpose == PurposeTournament && r.State == "completed" {
			if w, _ := SelectTournamentWinner(tournamentAttempts(runs, r.ID)); w != nil {
				out[r.ID] = w
			}
		}
	}
	return out
}

// svcWorkspaceBase tells which files the next run of a work item starts from:
// the last winner, which the node has to put in the main checkout first (nil
// before there is one), and the last run that changed the main checkout.
func svcWorkspaceBase(runs []StageRun) (winner *StageRun, last string) {
	winners := tournamentWinners(runs)
	for _, r := range runs {
		if r.Kind != KindStage {
			continue
		}
		if w := winners[r.ID]; w != nil {
			winner, last = w, w.ID
		} else if r.Purpose == "" {
			last = r.ID
		}
	}
	return winner, last
}

// svcStartTournament spawns a synthetic parent stage_run and N isolated child
// attempt runs sharing the same work item and node.
func (s *Service) svcStartTournament(ctx context.Context, wi *WorkItem, st blueprint.StageSpec, snap definition.Snapshot, decisionID, actorID string, attempt, n int) error {
	parentSRID, parentRunID, err := svcNewRunPair()
	if err != nil {
		return err
	}
	now := s.cfg.Now().UTC()
	parent := StageRun{
		ID: parentSRID, WorkItemID: wi.ID, Stage: st.Name, Kind: KindStage,
		Purpose: PurposeTournament, Worker: st.Worker, Attempt: attempt,
		RunID: parentRunID, TaskID: wi.BudgetTaskID, Lane: "slow",
		Branch: "", State: "running", StartedAt: &now, CreatedAt: now,
	}
	if err := s.cfg.Store.CreateStageRun(ctx, parent); err != nil {
		return err
	}
	wi.CurrentStage = st.Name
	wi.ActiveStageRunID = parent.ID
	wi.State = StateRunning
	wi.UpdatedAt = now
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}

	childIDs := make([]string, 0, n)
	for i := 1; i <= n; i++ {
		branchSlot := fmt.Sprintf("attempt-%d", i)
		childSpec := st
		childSpec.Prompt = TournamentPromptForAttempt(st.Prompt, i, n)
		sr, failReason, derr := s.svcDispatchBranch(ctx, wi, snap, st.Name, childSpec, KindStage, PurposeTournamentAttempt, st.Worker, parent.ID, actorID, attempt, branchSlot)
		if derr != nil {
			log.Printf("workitem: tournament dispatch failed wi=%s stage=%s branch=%s: %v", wi.ID, st.Name, branchSlot, derr)
			if failReason == "dispatch_failed" {
				return s.svcTransition(ctx, wi, "", StateBlocked, "dispatch_failed", st.Name, decisionID, "system", actorID, map[string]any{"error": derr.Error()})
			}
			return derr
		}
		childIDs = append(childIDs, sr.ID)
	}
	// Restore parent as ActiveStageRunID (child dispatches leave wi.ActiveStageRunID pointing at parent).
	wi.ActiveStageRunID = parent.ID
	wi.UpdatedAt = now
	if err := s.cfg.Store.Save(ctx, *wi); err != nil {
		return err
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.tournament_started", "foreman", "system:foreman", parent.ID, "", decisionID, map[string]any{
		"stage": st.Name, "best_of": n, "parent_stage_run_id": parent.ID, "child_stage_run_ids": childIDs,
	})
	return nil
}

// svcAdvanceTournament evaluates whether all children of a running tournament
// parent have reached terminal state; once all finish, picks the mechanical
// winner and advances the work item with ONLY that single winner.
func (s *Service) svcAdvanceTournament(ctx context.Context, wi *WorkItem, parent StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	allRuns, err := s.cfg.Store.ListStageRuns(ctx, wi.ID)
	if err != nil {
		return err
	}
	children := tournamentAttempts(allRuns, parent.ID)
	if len(children) == 0 {
		return nil
	}
	waiting := false
	for i, r := range children {
		if r.State == "queued" && s.cfg.Now().Sub(r.CreatedAt) > dispatchGrace {
			// Never marked sent, as in advance.
			claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, r.ID, "failed", "", nil, errDispatchLost, errDispatchLost)
			if err != nil {
				return err
			}
			if claimed != nil {
				s.svcCancelRun(ctx, wi.WorkspaceID, r.RunID)
				children[i] = *claimed
				continue
			}
		}
		waiting = waiting || r.State == "queued" || r.State == "running"
	}
	if waiting {
		return nil
	}

	winner, ranking := SelectTournamentWinner(children)
	if winner == nil {
		for _, r := range children {
			// Nobody lost: a branch could not finish, or nothing can be chosen
			// until a person answers. The stage waits, or runs again, as a whole.
			quota := r.State == "failed" && r.ErrorCode == ErrProviderQuota && s.cfg.Quota != nil
			if quota || r.ErrorCode == errNeedsInput || r.ErrorCode == errDispatchLost {
				claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, parent.ID, r.State, r.OutputText, r.OutputJSON, r.ErrorCode, r.ErrorMessage)
				if err != nil || claimed == nil {
					return err
				}
				return s.svcHandleTerminalRun(ctx, wi, *claimed, c, snap)
			}
		}
	}
	rankingMaps := make([]map[string]any, 0, len(ranking))
	var losers []string
	for _, sc := range ranking {
		rankingMaps = append(rankingMaps, map[string]any{
			"stage_run_id": sc.StageRunID, "branch": sc.Branch, "state": sc.State,
			"passed": sc.Passed, "exit_code": sc.ExitCode,
			"diff_added": sc.DiffAdded, "diff_deleted": sc.DiffDeleted, "runtime_ms": sc.RuntimeMS,
		})
		if winner == nil || sc.Branch != winner.Branch {
			losers = append(losers, sc.Branch)
		}
	}

	chosen := map[string]any{"ranking": rankingMaps, "loser_branches": losers}
	rationale := "no tournament attempt passed harness verification"
	parentState := "completed"
	var parentText string
	var parentJSON map[string]any
	if winner != nil {
		chosen["winner_branch"] = winner.Branch
		chosen["winner_stage_run_id"] = winner.ID
		rationale = fmt.Sprintf("mechanical winner %s (verify.passed=true, lowest diff_added then runtime_ms)", winner.Branch)
		parentText = winner.OutputText
		parentJSON = winner.OutputJSON
		if wi.Result == nil {
			wi.Result = map[string]any{}
		}
		wi.Result["winner_branch_slot"] = winner.Branch
		wi.Result["loser_branch_slots"] = losers
	} else {
		parentJSON = map[string]any{
			"summary": "all best-of-N tournament attempts failed verification",
			"outputs": map[string]any{},
			verifyOutputKey: map[string]any{
				"passed": false, "exit_code": 1, "diff_ok": false, "forbidden_ok": true,
			},
		}
	}

	ev, err := s.svcEvidence(ctx, wi, EvidenceTournamentSelect, MethodDeterministic, parent.Stage, nil, chosen, rationale, nil, "", parent.Worker, "")
	if err != nil {
		return err
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.tournament_completed", "system", "system:foreman", parent.ID, "", ev.ID, chosen)
	s.svcAudit(ctx, *wi, "system:foreman", "stage.tournament_completed", parent.RunID, "ok", rationale)

	claimed, err := s.cfg.Store.ClaimStageRunTerminal(ctx, parent.ID, parentState, parentText, parentJSON, "", "")
	if err != nil || claimed == nil {
		return err
	}
	return s.svcHandleTerminalRun(ctx, wi, *claimed, c, snap)
}
