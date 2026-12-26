package selfimprove

import (
	"context"
	"encoding/json"
	"regexp"
	"strings"
	"time"
)

var reResultFence = regexp.MustCompile("(?s)```aegis-improvement\\s*\\n(.*?)\\n```")

// ParseResult reads the last aegis-improvement block of a run's output. The
// validation verdict is computed here; one the agent claims is ignored.
func ParseResult(output string) ResultInput {
	var out ResultInput
	matches := reResultFence.FindAllStringSubmatch(output, -1)
	var errs []string
	found := false
	for i := len(matches) - 1; i >= 0 && !found; i-- {
		var r ResultInput
		if json.Unmarshal([]byte(strings.TrimSpace(matches[i][1])), &r) == nil {
			out, found = r, true
		}
	}
	if !found {
		errs = append(errs, "no aegis-improvement block in the run output")
	} else {
		if strings.TrimSpace(out.Title) == "" {
			errs = append(errs, "title_required")
		}
		if strings.TrimSpace(out.DiffPatch) == "" && out.Target != "app_code" {
			errs = append(errs, "diff_patch_required")
		}
	}
	out.Validation.OK = len(errs) == 0
	out.Validation.Errors = errs
	return out
}

// HandleRunTerminal turns the end of an improvement run into a proposal that
// waits for review, or fails it. A run that is not the proposal's current one,
// or that was already handled, is ignored.
func (e *Engine) HandleRunTerminal(ctx context.Context, proposalID, runID, state, output, errCode string) (Proposal, error) {
	p, err := e.Store.GetProposal(ctx, proposalID)
	if err != nil {
		return Proposal{}, err
	}
	if p.RunID != runID || p.Status != StatusRunning {
		return p, nil
	}
	if state != "completed" {
		reason := "run_" + state
		if errCode != "" {
			reason += ": " + errCode
		}
		return e.failProposal(ctx, p, p.CreatedBy, reason)
	}
	cfg, _, _, err := e.Resolve(ctx, p.FactoryID)
	if err != nil {
		return Proposal{}, err
	}
	return e.ProcessResult(ctx, ProcessResultInput{
		ProposalID: p.ID, Config: cfg, Result: ParseResult(output), PrincipalID: p.CreatedBy,
	})
}

// FailStale closes proposals whose run has not reported within maxAge, for
// instance because the gateway was down when it ended, and releases their
// failures for a later attempt. cancelRun stops an agent that may still work.
func (e *Engine) FailStale(ctx context.Context, maxAge time.Duration,
	cancelRun func(ctx context.Context, workspaceID, runID string) error) (int, error) {
	stale, err := e.Store.ListUnfinished(ctx, e.now().Add(-maxAge))
	if err != nil {
		return 0, err
	}
	n := 0
	for _, p := range stale {
		if p.RunID != "" && cancelRun != nil {
			// A node that cannot be reached must not keep the proposal open.
			_ = cancelRun(ctx, p.WorkspaceID, p.RunID)
		}
		if _, err := e.failProposal(ctx, p, p.CreatedBy, "run_timeout"); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}
