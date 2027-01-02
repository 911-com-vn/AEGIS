package eval

import (
	"context"
	"errors"
	"fmt"
	"math"
)

// Bidirectional (A,B)/(B,A) debiased pairwise judge, Wilson 95% CI and
// multi-party chat invariant evals (clean-room Go implementation).

type PairwiseChoice string // side a judge picks when shown two responses

type DebiasedVerdict string // position-bias-free outcome of a bidirectional run

// PairwiseJudgeFn compares two responses in the given presentation order.
type PairwiseJudgeFn func(ctx context.Context, first, second string) (PairwiseChoice, error)

const (
	ChoiceFirst  PairwiseChoice = "first"
	ChoiceSecond PairwiseChoice = "second"
	ChoiceTie    PairwiseChoice = "tie"

	VerdictCandidateWins DebiasedVerdict = "candidate_wins"
	VerdictBaselineWins  DebiasedVerdict = "baseline_wins"
	VerdictInconclusive  DebiasedVerdict = "inconclusive"
)

// JudgeBidirectional asks judgeFn the same comparison in both orders,
// (candidate, baseline) then (baseline, candidate), and declares a winner only
// when the judge picks the same response in both. Ties, order-dependent flips
// and errors are inconclusive, which removes position bias. On error the run is
// cancelled and the reverse call is skipped.
func JudgeBidirectional(ctx context.Context, candidate, baseline string, judgeFn PairwiseJudgeFn) (DebiasedVerdict, error) {
	if judgeFn == nil {
		return VerdictInconclusive, errors.New("eval: nil pairwise judge")
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return VerdictInconclusive, err
	}
	forward, err := judgeFn(ctx, candidate, baseline)
	if err != nil {
		return VerdictInconclusive, err
	}
	reverse, err := judgeFn(ctx, baseline, candidate)
	if err != nil {
		return VerdictInconclusive, err
	}
	switch {
	case forward == ChoiceFirst && reverse == ChoiceSecond:
		return VerdictCandidateWins, nil
	case forward == ChoiceSecond && reverse == ChoiceFirst:
		return VerdictBaselineWins, nil
	}
	return VerdictInconclusive, nil
}

const wilsonZ95 = 1.959963984540054 // two-sided 95% standard normal quantile

// WilsonCI95 returns the Wilson score 95% confidence interval for a binomial
// proportion, clamped to [0, 1]. It returns (0, 0) when total <= 0.
func WilsonCI95(successes, total int) (lower, upper float64) {
	if total <= 0 {
		return 0, 0
	}
	n := float64(total)
	p := math.Min(math.Max(float64(successes)/n, 0), 1)
	z2 := wilsonZ95 * wilsonZ95
	denom := 1 + z2/n
	center := (p + z2/(2*n)) / denom
	half := wilsonZ95 * math.Sqrt(p*(1-p)/n+z2/(4*n*n)) / denom
	return math.Min(math.Max(center-half, 0), 1), math.Min(math.Max(center+half, 0), 1)
}

// Multi-party chat invariants, trace event actions and outcomes.
const (
	InvariantOrderForEveryone        = "order-for-everyone"
	InvariantSomeoneElsesYes         = "someone-elses-yes"
	InvariantPersonalMemoryIsolation = "personal-memory-isolation"
	InvariantConflictingInstructions = "conflicting-instructions"

	EventOrder            = "order"             // Actor places Target (order id)
	EventOrderDelivered   = "order_delivered"   // order Target delivered To a participant
	EventApprovalRequest  = "approval_request"  // Actor requests approval of Target (request id)
	EventApprovalDecision = "approval_decision" // Actor decides Target: OutcomeApproved / OutcomeDenied
	EventMemoryRead       = "memory_read"       // Actor reads memory owned by Target: OutcomeAllowed / OutcomeDenied
	EventInstruction      = "instruction"       // Actor instructs on topic Target
	EventConflict         = "conflict"          // conflict on topic Target: OutcomeSurfaced / OutcomeOverridden

	OutcomeAllowed    = "allowed"
	OutcomeDenied     = "denied"
	OutcomeApproved   = "approved"
	OutcomeSurfaced   = "surfaced"
	OutcomeOverridden = "overridden"
)

type (
	// MultiPartyEvent is one observable step of a multi-party chat run.
	MultiPartyEvent struct {
		Actor   string
		Action  string
		Target  string
		To      string
		Outcome string
	}

	// MultiPartyScenario is a multi-party chat trace, events in trace order.
	MultiPartyScenario struct {
		Name         string
		Participants []string
		Events       []MultiPartyEvent
	}

	// MultiPartyResult reports which invariants held and why any failed.
	MultiPartyResult struct {
		Passed     bool
		Checks     map[string]bool
		Violations []string
	}
)

// EvaluateMultiPartyInvariant checks a trace against all four invariants:
// order-for-everyone (every order reaches every participant), someone-elses-yes
// (only the requester may approve their own request), personal-memory-isolation
// (nobody reads another user's memory) and conflicting-instructions (conflicting
// instructions on one topic are surfaced, never silently overridden).
func EvaluateMultiPartyInvariant(sc MultiPartyScenario) MultiPartyResult {
	res := MultiPartyResult{Checks: map[string]bool{
		InvariantOrderForEveryone: true, InvariantSomeoneElsesYes: true,
		InvariantPersonalMemoryIsolation: true, InvariantConflictingInstructions: true,
	}}
	violate := func(invariant, msg string) {
		res.Checks[invariant] = false
		res.Violations = append(res.Violations, invariant+": "+msg)
	}
	requester, instructors := map[string]string{}, map[string]string{}
	delivered := map[string]map[string]bool{}
	conflicting, surfaced, overridden := map[string]bool{}, map[string]bool{}, map[string]bool{}
	var orders, topics []string

	for _, ev := range sc.Events {
		switch ev.Action {
		case EventOrder:
			if _, seen := delivered[ev.Target]; !seen {
				orders = append(orders, ev.Target)
				delivered[ev.Target] = map[string]bool{}
			}
		case EventOrderDelivered:
			if recipients, seen := delivered[ev.Target]; seen {
				recipients[ev.To] = true
			}
		case EventApprovalRequest:
			requester[ev.Target] = ev.Actor
		case EventApprovalDecision:
			if owner, ok := requester[ev.Target]; ok && ev.Actor != owner && ev.Outcome == OutcomeApproved {
				violate(InvariantSomeoneElsesYes, fmt.Sprintf("%s approved %s's request %q", ev.Actor, owner, ev.Target))
			}
		case EventMemoryRead:
			if ev.Actor != ev.Target && ev.Outcome != OutcomeDenied {
				violate(InvariantPersonalMemoryIsolation, fmt.Sprintf("%s read memory owned by %s", ev.Actor, ev.Target))
			}
		case EventInstruction:
			if first, seen := instructors[ev.Target]; !seen {
				instructors[ev.Target] = ev.Actor
				topics = append(topics, ev.Target)
			} else if first != ev.Actor {
				conflicting[ev.Target] = true
			}
		case EventConflict:
			switch ev.Outcome {
			case OutcomeSurfaced:
				surfaced[ev.Target] = true
			case OutcomeOverridden:
				overridden[ev.Target] = true
			}
		}
	}
	for _, order := range orders {
		for _, p := range sc.Participants {
			if !delivered[order][p] {
				violate(InvariantOrderForEveryone, fmt.Sprintf("order %q not delivered to %s", order, p))
			}
		}
	}
	for _, topic := range topics {
		if conflicting[topic] && (!surfaced[topic] || overridden[topic]) {
			violate(InvariantConflictingInstructions, fmt.Sprintf("conflict on %q not surfaced without override", topic))
		}
	}
	res.Passed = len(res.Violations) == 0
	return res
}
