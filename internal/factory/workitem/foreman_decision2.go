package workitem

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

func buildForemanDecisionContext(wi WorkItem, sr *StageRun) string {
	var b strings.Builder
	fmt.Fprintf(&b, "WORK_ITEM: %s\nTITLE: %s\n", wi.ID, strings.TrimSpace(wi.Title))
	if body := strings.TrimSpace(wi.Body); body != "" {
		if len(body) > 2000 {
			body = body[:2000]
		}
		fmt.Fprintf(&b, "BODY:\n%s\n", body)
	}
	if sr != nil {
		fmt.Fprintf(&b, "\nSTAGE: %s (state=%s, attempt=%d)\n", sr.Stage, sr.State, sr.Attempt)
		if sr.OutputJSON != nil {
			if raw, err := json.Marshal(sr.OutputJSON); err == nil {
				s := string(raw)
				if len(s) > 6000 {
					s = s[:6000]
				}
				fmt.Fprintf(&b, "OUTPUT_JSON:\n%s\n", s)
			}
		}
		if txt := strings.TrimSpace(sr.OutputText); txt != "" {
			if len(txt) > 3000 {
				txt = txt[len(txt)-3000:]
			}
			fmt.Fprintf(&b, "OUTPUT_TEXT:\n%s\n", txt)
		}
	}
	return b.String()
}

func toForemanCandidates(edges []blueprint.Edge) []decision.ForemanEdgeCandidate {
	out := make([]decision.ForemanEdgeCandidate, 0, len(edges))
	for _, e := range edges {
		out = append(out, decision.ForemanEdgeCandidate{
			Index:  e.Index,
			Target: e.Target,
			When:   e.When,
		})
	}
	return out
}

// svcTryDecision2Entry evaluates multi-edge blueprint start conditions via
// Gemini Decision 2 (~170ms) before falling back to a full Foreman container.
func (s *Service) svcTryDecision2Entry(ctx context.Context, wi *WorkItem, c *blueprint.Compiled, snap definition.Snapshot, candidates []blueprint.Edge, actorID string) (bool, error) {
	if s.cfg.DecisionClient == nil || !s.cfg.DecisionClient.Enabled() || len(candidates) == 0 {
		return false, nil
	}
	res := s.cfg.DecisionClient.RouteForemanTransition(ctx, false, buildForemanDecisionContext(*wi, nil), toForemanCandidates(candidates), 0.90)
	if !res.Matched || res.Target == "" {
		return false, nil
	}
	conf := res.Confidence
	ev, err := s.svcEvidence(ctx, wi, EvidenceEntry, MethodForeman, "", candidates,
		map[string]any{"to": res.Target, "rule_index": res.EdgeIndex, "fast_path": "decision2"},
		fmt.Sprintf("decision2 fast-path entry (conf=%.3f, clear=%.3f)", res.Confidence, res.ClearProb),
		&conf, "", "decision2", res.Source)
	if err != nil {
		return true, err
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.decision_routed", "system", "system:foreman", "", "", ev.ID, map[string]any{
		"purpose": PurposeEntry, "to": res.Target, "rule_index": res.EdgeIndex,
		"model": res.Source, "confidence": res.Confidence, "clear_prob": res.ClearProb, "latency_ms": res.LatencyMS,
	})
	return true, s.svcEnterTarget(ctx, wi, c, snap, res.Target, ev.ID, actorID)
}

// svcTryDecision2GateWhen evaluates a gate's `when` clause in ~150ms.
// Fail-closed: skips the gate ONLY when Decision 2 returns ConfidentSkip
// (trigger prob < 0.10 AND confidence >= 0.95). Opens immediately on confident
// trigger; returns handled=false on ambiguity to fall back to Foreman.
func (s *Service) svcTryDecision2GateWhen(ctx context.Context, wi *WorkItem, sr *StageRun, gspec blueprint.GateSpec, actorID string) (handled bool, skipped bool, err error) {
	if s.cfg.DecisionClient == nil || !s.cfg.DecisionClient.Enabled() || strings.TrimSpace(gspec.When) == "" {
		return false, false, nil
	}
	res := s.cfg.DecisionClient.EvaluateGateWhen(ctx, false, buildForemanDecisionContext(*wi, sr), gspec.Name, gspec.When, 0.95)
	if !res.Decided {
		return false, false, nil
	}
	conf := res.Confidence
	if res.ConfidentSkip && !res.ShouldOpen {
		ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, sr.Stage, nil,
			map[string]any{"gate_skip": true, "fast_path": "decision2"},
			fmt.Sprintf("decision2 skipped gate (prob=%.3f, conf=%.3f)", res.Probability, res.Confidence),
			&conf, "", "decision2", res.Source)
		if err != nil {
			return true, false, err
		}
		gateID, err := svcNewID("gate_")
		if err != nil {
			return true, false, err
		}
		if _, err := s.cfg.Store.CreateGateDecision(ctx, GateDecision{
			ID: gateID, WorkItemID: wi.ID, StageRunID: sr.ID, Stage: sr.Stage,
			Gate: gspec.Name, Decision: DecisionNotOpened, Prompt: gspec.Prompt, Outputs: gspec.Outputs,
			WhenText: gspec.When, EvidenceID: ev.ID, OpenedBy: "system:foreman", OpenedAt: s.cfg.Now().UTC(),
		}); err != nil {
			return true, false, err
		}
		return true, true, nil
	}
	ev, err := s.svcEvidence(ctx, wi, EvidenceGateWhen, MethodForeman, sr.Stage, nil,
		map[string]any{"gate_open": true, "fast_path": "decision2"},
		fmt.Sprintf("decision2 opened gate (prob=%.3f, conf=%.3f)", res.Probability, res.Confidence),
		&conf, "", "decision2", res.Source)
	if err != nil {
		return true, false, err
	}
	return true, false, s.svcOpenGate(ctx, wi, sr, gspec, 1, ev.ID, actorID)
}

// svcTryDecision2Transition evaluates open outgoing edges via Gemini Decision 2
// (~170ms) so clear transitions skip spawning a ~34s Foreman LLM container.
func (s *Service) svcTryDecision2Transition(ctx context.Context, wi *WorkItem, sr *StageRun, c *blueprint.Compiled, snap definition.Snapshot, open []blueprint.Edge, actorID string) (bool, error) {
	if s.cfg.DecisionClient == nil || !s.cfg.DecisionClient.Enabled() || len(open) == 0 {
		return false, nil
	}
	res := s.cfg.DecisionClient.RouteForemanTransition(ctx, false, buildForemanDecisionContext(*wi, sr), toForemanCandidates(open), 0.90)
	if !res.Matched || res.Target == "" {
		return false, nil
	}
	// Preserve loop brakes when routing back into the same stage on verify refusal.
	if res.Target == sr.Stage && sr.ID != "" {
		brake, err := s.svcEvaluateVerifyRefusalBrake(ctx, *wi, *sr)
		if err != nil {
			return true, err
		}
		if !brake.AllowRetry {
			_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.loop_brake", "system", "system:foreman", sr.ID, "", "", map[string]any{
				"stage": sr.Stage, "stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
				"failure_fingerprint": brake.Fingerprint, "failure_tail": brake.FailureTail,
				"triage_category": brake.TriageCategory, "triage_confidence": brake.TriageConf,
			})
			s.svcAudit(ctx, *wi, "system:foreman", "stage.loop_brake", sr.RunID, "blocked", brake.BrakeReason)
			return true, s.svcTransition(ctx, wi, "", StateAwaitingHuman, brake.BrakeReason, sr.Stage, "", "system", "system:foreman", map[string]any{
				"stage_run_id": sr.ID, "brake_reason": brake.BrakeReason,
				"failure_fingerprint": brake.Fingerprint, "triage_category": brake.TriageCategory,
			})
		}
	}
	conf := res.Confidence
	ev, err := s.svcEvidence(ctx, wi, EvidenceTransition, MethodForeman, sr.Stage, open,
		map[string]any{"to": res.Target, "rule_index": res.EdgeIndex, "fast_path": "decision2"},
		fmt.Sprintf("decision2 fast-path transition (conf=%.3f, clear=%.3f)", res.Confidence, res.ClearProb),
		&conf, "", "decision2", res.Source)
	if err != nil {
		return true, err
	}
	_, _ = s.svcAppendEvent(ctx, wi.ID, "stage.decision_routed", "system", "system:foreman", sr.ID, "", ev.ID, map[string]any{
		"purpose": PurposeTransition, "stage": sr.Stage, "to": res.Target, "rule_index": res.EdgeIndex,
		"model": res.Source, "confidence": res.Confidence, "clear_prob": res.ClearProb, "latency_ms": res.LatencyMS,
	})
	return true, s.svcEnterTarget(ctx, wi, c, snap, res.Target, ev.ID, actorID)
}
