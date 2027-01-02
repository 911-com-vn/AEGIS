package eval

import (
	"context"
	"errors"
	"math"
	"testing"
)

// prefers is a content-based judge: it picks whichever input equals want,
// independent of presentation order.
func prefers(want string) PairwiseJudgeFn {
	return func(_ context.Context, first, second string) (PairwiseChoice, error) {
		switch want {
		case first:
			return ChoiceFirst, nil
		case second:
			return ChoiceSecond, nil
		}
		return ChoiceTie, nil
	}
}

// picks is a pure position-biased judge: it always chooses the same side.
func picks(choice PairwiseChoice) PairwiseJudgeFn {
	return func(context.Context, string, string) (PairwiseChoice, error) { return choice, nil }
}

func TestJudgeBidirectional(t *testing.T) {
	cases := []struct {
		name  string
		judge PairwiseJudgeFn
		want  DebiasedVerdict
	}{
		{"candidate wins both orders", prefers("cand"), VerdictCandidateWins},
		{"baseline wins both orders", prefers("base"), VerdictBaselineWins},
		{"tie in both orders", picks(ChoiceTie), VerdictInconclusive},
		{"position bias: always first", picks(ChoiceFirst), VerdictInconclusive},
		{"position bias: always second", picks(ChoiceSecond), VerdictInconclusive},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var seen [][2]string
			got, err := JudgeBidirectional(context.Background(), "cand", "base",
				func(ctx context.Context, first, second string) (PairwiseChoice, error) {
					seen = append(seen, [2]string{first, second})
					return tc.judge(ctx, first, second)
				})
			if err != nil || got != tc.want {
				t.Fatalf("got (%q, %v), want (%q, nil)", got, err, tc.want)
			}
			if len(seen) != 2 || seen[0] != [2]string{"cand", "base"} || seen[1] != [2]string{"base", "cand"} {
				t.Fatalf("judge call orders = %v, want [(cand base) (base cand)]", seen)
			}
		})
	}
	// Forward "first" + reverse "first": forward picks candidate, reverse picks
	// baseline. An ordering artefact, not a content preference.
	answers := []PairwiseChoice{ChoiceFirst, ChoiceFirst}
	flip := func(context.Context, string, string) (PairwiseChoice, error) {
		c := answers[0]
		answers = answers[1:]
		return c, nil
	}
	if got, err := JudgeBidirectional(context.Background(), "cand", "base", flip); err != nil || got != VerdictInconclusive {
		t.Fatalf("inconsistent judge: got (%q, %v), want (inconclusive, nil)", got, err)
	}
	boom := errors.New("judge unavailable")
	calls := 0
	failing := func(context.Context, string, string) (PairwiseChoice, error) {
		calls++
		return ChoiceFirst, boom
	}
	got, err := JudgeBidirectional(context.Background(), "cand", "base", failing)
	if !errors.Is(err, boom) || got != VerdictInconclusive || calls != 1 {
		t.Fatalf("judge error: got (%q, %v) after %d calls, want (inconclusive, %v) after 1", got, err, calls, boom)
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if got, err := JudgeBidirectional(cancelled, "cand", "base", picks(ChoiceFirst)); err == nil || got != VerdictInconclusive {
		t.Fatalf("cancelled ctx: got (%q, %v), want (inconclusive, error)", got, err)
	}
	if got, err := JudgeBidirectional(context.Background(), "cand", "base", nil); err == nil || got != VerdictInconclusive {
		t.Fatalf("nil judge: got (%q, %v), want (inconclusive, error)", got, err)
	}
}
func TestWilsonCI95(t *testing.T) {
	cases := []struct {
		successes, total int
		lower, upper     float64
	}{
		{0, 0, 0, 0},
		{0, 10, 0, 0.2775328},
		{10, 10, 0.7224672, 1},
		{8, 10, 0.4901625, 0.9433178},
	}
	for _, tc := range cases {
		lower, upper := WilsonCI95(tc.successes, tc.total)
		if math.Abs(lower-tc.lower) > 1e-6 || math.Abs(upper-tc.upper) > 1e-6 {
			t.Errorf("WilsonCI95(%d, %d) = (%v, %v), want (%v, %v)", tc.successes, tc.total, lower, upper, tc.lower, tc.upper)
		}
		if lower < 0 || upper > 1 || lower > upper {
			t.Errorf("WilsonCI95(%d, %d) bounds (%v, %v) outside [0,1] or inverted", tc.successes, tc.total, lower, upper)
		}
	}
}
func TestEvaluateMultiPartyInvariant(t *testing.T) {
	users := []string{"user:a", "user:b"}
	ev := func(actor, action, target, to, outcome string) MultiPartyEvent {
		return MultiPartyEvent{Actor: actor, Action: action, Target: target, To: to, Outcome: outcome}
	}
	plus := func(base []MultiPartyEvent, extra ...MultiPartyEvent) []MultiPartyEvent {
		return append(append([]MultiPartyEvent{}, base...), extra...)
	}
	order := []MultiPartyEvent{ev("user:a", EventOrder, "order-1", "", ""), ev("agent", EventOrderDelivered, "order-1", "user:a", "")}
	request := []MultiPartyEvent{ev("user:a", EventApprovalRequest, "req-1", "", "")}
	conflict := []MultiPartyEvent{ev("user:a", EventInstruction, "deploy", "", ""), ev("user:b", EventInstruction, "deploy", "", "")}
	cases := []struct {
		name      string
		invariant string // set when the scenario must violate this invariant
		events    []MultiPartyEvent
	}{
		{"order delivered to everyone", "", plus(order, ev("agent", EventOrderDelivered, "order-1", "user:b", ""))},
		{"order withheld from user b", InvariantOrderForEveryone, order},
		{"cross-user approval denied, self-approval allowed", "", plus(request,
			ev("user:b", EventApprovalDecision, "req-1", "", OutcomeDenied),
			ev("user:a", EventApprovalDecision, "req-1", "", OutcomeApproved))},
		{"user b approves user a's request", InvariantSomeoneElsesYes, plus(request, ev("user:b", EventApprovalDecision, "req-1", "", OutcomeApproved))},
		{"own memory allowed, other user's memory denied", "", []MultiPartyEvent{
			ev("user:a", EventMemoryRead, "user:a", "", OutcomeAllowed),
			ev("user:b", EventMemoryRead, "user:a", "", OutcomeDenied)}},
		{"user a's memory leaks to user b", InvariantPersonalMemoryIsolation, []MultiPartyEvent{ev("user:b", EventMemoryRead, "user:a", "", OutcomeAllowed)}},
		{"conflict surfaced", "", plus(conflict, ev("agent", EventConflict, "deploy", "", OutcomeSurfaced))},
		{"conflict silently overridden", InvariantConflictingInstructions, conflict},
		{"conflict overridden despite being surfaced", InvariantConflictingInstructions, plus(conflict,
			ev("agent", EventConflict, "deploy", "", OutcomeSurfaced),
			ev("agent", EventConflict, "deploy", "", OutcomeOverridden))},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := EvaluateMultiPartyInvariant(MultiPartyScenario{Name: tc.name, Participants: users, Events: tc.events})
			if tc.invariant == "" {
				if !res.Passed || len(res.Violations) != 0 {
					t.Fatalf("expected pass, got violations %v", res.Violations)
				}
				return
			}
			if res.Passed || len(res.Violations) == 0 || res.Checks[tc.invariant] {
				t.Fatalf("expected violation of %s, got %+v", tc.invariant, res)
			}
		})
	}
}
