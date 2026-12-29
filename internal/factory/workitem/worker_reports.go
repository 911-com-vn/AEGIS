package workitem

import (
	"context"
	"fmt"
	"log"
	"strings"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	// errNeedsInput marks a stage run that ended with a question to a person.
	errNeedsInput = "needs_input"
	// maxStageQuestions is how often one stage may ask before a person has to
	// decide how the work item goes on.
	maxStageQuestions = 2

	// EventIgnoredInstructions reports instructions a worker found in what it
	// read and did not follow.
	EventIgnoredInstructions = "stage.ignored_instructions"
	eventNeedsInput          = "stage.needs_input"
)

func svcIgnoredInstructions(kind, outputText string) ([]blueprint.IgnoredInstruction, int) {
	parse := ParseOutputEnvelope
	if kind == KindForemanTurn {
		parse = ParseDecisionEnvelope
	}
	env, _ := parse(outputText)
	return blueprint.IgnoredInstructions(env)
}

// svcReportIgnored tells the operators. The run itself is not affected, not
// even when the report cannot be stored.
func (s *Service) svcReportIgnored(ctx context.Context, sr StageRun, list []blueprint.IgnoredInstruction, total int) {
	entries := make([]map[string]any, 0, len(list))
	brief := make([]string, 0, len(list))
	for _, in := range list {
		entries = append(entries, map[string]any{"where": in.Where, "what": in.What})
		brief = append(brief, fmt.Sprintf("%q: %q", in.Where, in.What))
	}
	err := s.withWorkItemTx(ctx, func(ctx context.Context) error {
		wi, err := s.cfg.Store.Lock(ctx, sr.WorkItemID)
		if err != nil {
			return err
		}
		if _, err := s.svcAppendEvent(ctx, wi.ID, EventIgnoredInstructions, "agent", sr.Worker, sr.ID, "", "", map[string]any{
			"stage": sr.Stage, "stage_run_id": sr.ID, "run_id": sr.RunID, "worker": sr.Worker, "count": total, "instructions": entries,
		}); err != nil {
			return err
		}
		s.svcAudit(ctx, wi, "agent:"+sr.Worker, EventIgnoredInstructions, sr.RunID, "denied", fmt.Sprintf("count=%d; %s", total, strings.Join(brief, "; ")))
		return nil
	})
	if err != nil {
		log.Printf("workitem: ignored instructions wi=%s run=%s: %v", sr.WorkItemID, sr.RunID, err)
	}
}

// svcQuestions counts how often a stage has asked. The attempts of a
// tournament ask through their parent.
func (s *Service) svcQuestions(ctx context.Context, wiID, stage string) (int, error) {
	runs, err := s.cfg.Store.ListStageRuns(ctx, wiID)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range runs {
		if r.Stage == stage && r.ErrorCode == errNeedsInput && r.Purpose != PurposeTournamentAttempt {
			n++
		}
	}
	return n, nil
}

// svcMayAsk says whether a run is told how to ask. Nobody answers a benchmark,
// and a foreman has ask_human.
func (s *Service) svcMayAsk(ctx context.Context, wi WorkItem, kind, stage string) (bool, error) {
	if kind != KindStage || wi.Source == "benchmark" {
		return false, nil
	}
	n, err := s.svcQuestions(ctx, wi.ID, stage)
	return n < maxStageQuestions, err
}

// svcHandleQuestion passes the question of a stage run on to a person. The item
// keeps pointing at that run, so it can only go on by running the stage again.
func (s *Service) svcHandleQuestion(ctx context.Context, wi *WorkItem, sr StageRun, c *blueprint.Compiled, snap definition.Snapshot) error {
	st, ok := svcScope(c, *wi).Stages[sr.Stage]
	if !ok {
		return fmt.Errorf("%w: stage %q", ErrUnknownStage, sr.Stage)
	}
	if s.svcHasStageEvent(ctx, wi.ID, sr.ID, eventNeedsInput) {
		// Asked before and running again: a person answered.
		return s.svcRunStage(ctx, wi, st, snap, "", "system:foreman", sr.Attempt)
	}
	ask := blueprint.ReadNeedsInput(sr.OutputJSON)
	if ask == nil {
		ask = &blueprint.NeedsInput{Question: "The worker needs input."}
	}
	if _, err := s.svcAppendEvent(ctx, wi.ID, eventNeedsInput, "agent", sr.Worker, sr.ID, "", "", map[string]any{
		"stage": sr.Stage, "stage_run_id": sr.ID, "run_id": sr.RunID, "worker": sr.Worker, "question": ask.Question, "done_so_far": ask.DoneSoFar,
	}); err != nil {
		return err
	}
	s.svcAudit(ctx, *wi, "agent:"+sr.Worker, eventNeedsInput, sr.RunID, "ok", "")
	if wi.Source == "benchmark" {
		wi.ActiveStageRunID = ""
		return s.svcTransition(ctx, wi, "", StateBlocked, errNeedsInput, sr.Stage, "", "system", "system:foreman", nil)
	}
	from := Message{WorkItemID: wi.ID, Role: "stage", ActorType: "agent", ActorID: sr.Worker, RefKind: "stage_run", RefID: sr.ID, RunID: sr.RunID}
	if ask.DoneSoFar != "" {
		// Its own message: the question alone goes to GitHub or Slack.
		report := from
		report.MessageKind, report.Body, report.CreatedAt = "stage_report", ask.DoneSoFar, s.cfg.Now().UTC()
		if _, err := s.cfg.Store.AppendMessage(ctx, report); err != nil {
			return err
		}
	}
	n, err := s.svcQuestions(ctx, wi.ID, sr.Stage)
	if err != nil {
		return err
	}
	if n > maxStageQuestions {
		wi.ActiveStageRunID = ""
		return s.svcAskHuman(ctx, wi, fmt.Sprintf("Stage %q asked again after %d answers. How should it proceed? Its question: %s",
			sr.Stage, maxStageQuestions, ask.Question), sr.Stage, "system:foreman")
	}
	from.Body = ask.Question
	return s.svcAsk(ctx, wi, from, sr.Stage, "system:foreman")
}
