package selfimprove

import (
	"context"
	"errors"
	"fmt"
	"math"
	"os"
	"path"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/budget"
)

// ---- F20-F2: candidate path allowlist -------------------------------------

// allowedCandidatePrefixes are the only harness areas an improvement
// candidate may modify. Golden suites, scorers and the evaluator are locked to
// the baseline snapshot so a candidate cannot game its own regression gate.
var allowedCandidatePrefixes = []string{
	"workers/",
	"skills/",
	"routers/",
	"self-improvement/",
}

var deniedCandidatePrefixes = []string{
	"benchmarks/",
	"scorers/",
	"evaluator/",
	".github/",
	"internal/factory/eval/",
}

var deniedCandidateSegments = []string{"evaluator"}

// ValidateCandidatePaths enforces the F20-F2 path allowlist on both the
// declared files_changed list and every path referenced by the unified diff.
func ValidateCandidatePaths(files []string, diff string) error {
	seen := map[string]struct{}{}
	for _, f := range files {
		p, err := normalizeCandidatePath(f)
		if err != nil {
			return err
		}
		seen[p] = struct{}{}
	}
	for _, p := range diffPaths(diff) {
		np, err := normalizeCandidatePath(p)
		if err != nil {
			return err
		}
		seen[np] = struct{}{}
	}
	if len(seen) == 0 {
		return errors.New("candidate changed no allowed files")
	}
	return nil
}

func normalizeCandidatePath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("empty candidate path")
	}
	if strings.ContainsRune(p, '\\') || strings.IndexByte(p, 0) >= 0 {
		return "", fmt.Errorf("invalid candidate path %q", raw)
	}
	if strings.HasPrefix(p, "/") || strings.HasPrefix(p, "~") || strings.Contains(p, ":") {
		return "", fmt.Errorf("non-relative candidate path %q", raw)
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." || seg == "." {
			return "", fmt.Errorf("path traversal in candidate path %q", raw)
		}
	}
	clean := path.Clean(p)
	if clean != p || clean == "." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("non-canonical candidate path %q", raw)
	}
	lower := strings.ToLower(clean)
	for _, bad := range deniedCandidatePrefixes {
		if strings.HasPrefix(lower, bad) {
			return "", fmt.Errorf("candidate may not modify protected path %q", raw)
		}
	}
	for _, seg := range strings.Split(lower, "/") {
		for _, bad := range deniedCandidateSegments {
			if seg == bad || strings.HasPrefix(seg, bad+".") {
				return "", fmt.Errorf("candidate may not modify protected path %q", raw)
			}
		}
	}
	allowed := false
	for _, prefix := range allowedCandidatePrefixes {
		if strings.HasPrefix(lower, prefix) && len(clean) > len(prefix) {
			allowed = true
			break
		}
	}
	if !allowed {
		return "", fmt.Errorf("candidate path %q is outside the allowlist (workers/, skills/, routers/, self-improvement/)", raw)
	}
	return clean, nil
}

// diffPaths extracts candidate paths from unified diff headers. It never
// executes or trusts the diff body; only file header lines are parsed.
func diffPaths(diff string) []string {
	if strings.TrimSpace(diff) == "" {
		return nil
	}
	out := []string{}
	add := func(p string) {
		p = strings.TrimSpace(p)
		p = strings.TrimSuffix(p, "\r")
		if p == "" || p == "/dev/null" {
			return
		}
		p = strings.TrimPrefix(p, "a/")
		p = strings.TrimPrefix(p, "b/")
		if i := strings.IndexByte(p, '\t'); i >= 0 {
			p = p[:i]
		}
		out = append(out, strings.TrimSpace(p))
	}
	for _, line := range strings.Split(diff, "\n") {
		line = strings.TrimSuffix(line, "\r")
		switch {
		case strings.HasPrefix(line, "diff --git "):
			rest := strings.TrimSpace(strings.TrimPrefix(line, "diff --git "))
			fields := strings.Fields(rest)
			if len(fields) == 2 {
				add(fields[0])
				add(fields[1])
			}
		case strings.HasPrefix(line, "+++ "):
			add(strings.TrimPrefix(line, "+++ "))
		case strings.HasPrefix(line, "--- "):
			add(strings.TrimPrefix(line, "--- "))
		case strings.HasPrefix(line, "rename from "):
			add(strings.TrimPrefix(line, "rename from "))
		case strings.HasPrefix(line, "rename to "):
			add(strings.TrimPrefix(line, "rename to "))
		}
	}
	return out
}

// ValidateEvalCoverage enforces the F20-F2 fail-closed gate: 100% of golden
// trials must have succeeded and no unknown/failed/blocked/cancelled/timeout
// trial or explicit fail reason may be present.
func ValidateEvalCoverage(e EvalResult) error {
	if e.FailReason != "" {
		return fmt.Errorf("benchmark reported failure: %s", e.FailReason)
	}
	if e.TotalTrials <= 0 {
		return errors.New("coverage_incomplete: no trials executed")
	}
	if !e.CoverageComplete || e.Coverage < 0.999999 || math.IsNaN(e.Coverage) || e.Coverage > 1.000001 {
		return fmt.Errorf("coverage_incomplete: coverage=%.4f", e.Coverage)
	}
	if e.UnknownTrials > 0 {
		return fmt.Errorf("unknown_trials=%d", e.UnknownTrials)
	}
	if e.FailedTrials > 0 {
		return fmt.Errorf("failed_trials=%d", e.FailedTrials)
	}
	if e.BlockedTrials > 0 {
		return fmt.Errorf("blocked_trials=%d", e.BlockedTrials)
	}
	if e.CancelledTrials > 0 {
		return fmt.Errorf("cancelled_trials=%d", e.CancelledTrials)
	}
	if e.TimeoutTrials > 0 {
		return fmt.Errorf("timeout_trials=%d", e.TimeoutTrials)
	}
	if e.SucceededTrials != e.TotalTrials {
		return fmt.Errorf("succeeded_trials=%d does not cover total_trials=%d", e.SucceededTrials, e.TotalTrials)
	}
	sum := e.SucceededTrials + e.UnknownTrials + e.FailedTrials + e.BlockedTrials + e.CancelledTrials + e.TimeoutTrials
	if sum != e.TotalTrials {
		return fmt.Errorf("trial accounting mismatch: accounted=%d total=%d", sum, e.TotalTrials)
	}
	return nil
}

// ---- F20-F4: cooldown + daily caps + manual rate limit ---------------------

const (
	// MinCooldown is the normative minimum cooldown after any non-accepted
	// terminal state of a proposal (rejected/expired/failed/cancelled).
	MinCooldown = 6 * time.Hour
	// DefaultDailyProposalCap caps proposals created per factory per 24h.
	DefaultDailyProposalCap = 10
	// DefaultDailyBudgetUSD caps the sum of imp: budgets spent per factory per 24h.
	DefaultDailyBudgetUSD = 20.0
	// DefaultManualRateLimit is the minimum gap between manual Run now calls.
	DefaultManualRateLimit = 60 * time.Second
	// MaxDailyWindow bounds the rolling window for daily caps.
	MaxDailyWindow = 24 * time.Hour
)

// QuotaError is returned for manual runs that hit a rate limit, daily
// proposal cap or daily budget cap. Router maps it to HTTP 429.
type QuotaError struct {
	Code       string
	RetryAfter time.Duration
}

func (e *QuotaError) Error() string { return e.Code }

// RetryAfterSeconds returns the whole-second retry hint (>=1).
func (e *QuotaError) RetryAfterSeconds() int {
	if e == nil || e.RetryAfter <= 0 {
		return 1
	}
	s := int(math.Ceil(e.RetryAfter.Seconds()))
	if s < 1 {
		s = 1
	}
	return s
}

func (e *Engine) cooldown() time.Duration {
	d := e.Cooldown
	if d <= 0 {
		if raw := strings.TrimSpace(os.Getenv("AEGIS_SELFIMPROVE_COOLDOWN")); raw != "" {
			if parsed, err := time.ParseDuration(raw); err == nil {
				d = parsed
			}
		}
	}
	if d < MinCooldown {
		d = MinCooldown
	}
	return d
}

func (e *Engine) dailyProposalCap() int {
	n := e.DailyProposalCap
	if n <= 0 {
		if raw := strings.TrimSpace(os.Getenv("AEGIS_SELFIMPROVE_DAILY_PROPOSAL_CAP")); raw != "" {
			if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
				n = parsed
			}
		}
	}
	if n <= 0 {
		n = DefaultDailyProposalCap
	}
	return n
}

func (e *Engine) dailyBudgetUSD() float64 {
	v := e.DailyBudgetUSD
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		if raw := strings.TrimSpace(os.Getenv("AEGIS_SELFIMPROVE_DAILY_BUDGET_USD")); raw != "" {
			if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				v = parsed
			}
		}
	}
	if v <= 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		v = DefaultDailyBudgetUSD
	}
	return v
}

func (e *Engine) manualRateLimit() time.Duration {
	d := e.ManualRateLimit
	if d <= 0 {
		if raw := strings.TrimSpace(os.Getenv("AEGIS_SELFIMPROVE_MANUAL_RATE_LIMIT")); raw != "" {
			if parsed, err := time.ParseDuration(raw); err == nil {
				d = parsed
			}
		}
	}
	if d <= 0 {
		d = DefaultManualRateLimit
	}
	return d
}

// proposalClosedAt returns the terminal timestamp for a closed proposal.
func proposalClosedAt(p Proposal) time.Time {
	if p.ClosedAt != nil && !p.ClosedAt.IsZero() {
		return p.ClosedAt.UTC()
	}
	return p.UpdatedAt.UTC()
}

// quotaState is the per-tick accounting snapshot for the manual rate limit,
// daily proposal cap and daily imp: spend cap. It is decremented as proposals
// are created inside one Tick so a single tick cannot overshoot the cap.
type quotaState struct {
	now               time.Time
	manualWindow      time.Duration
	hasManual         bool
	latestManual      time.Time
	dailyCount        int
	dailyCap          int
	spentTenths       int
	dailyBudgetTenths int
	dayAgo            time.Time
	oldestDaily       time.Time
	hasOldest         bool
}

// loadQuotaState reads recent proposals and budget spend. It is fail-closed
// when the store cannot list proposals for accounting.
func (e *Engine) loadQuotaState(ctx context.Context, factoryID, trigger string, now time.Time) (*quotaState, error) {
	recent, err := e.listRecentProposals(ctx, factoryID, now)
	if err != nil {
		return nil, fmt.Errorf("self_improvement.quota_check_failed: %w", err)
	}
	st := &quotaState{
		now:               now,
		manualWindow:      e.manualRateLimit(),
		dailyCap:          e.dailyProposalCap(),
		dailyBudgetTenths: budgetTenthsFromUSD(e.dailyBudgetUSD()),
		dayAgo:            now.Add(-MaxDailyWindow),
	}
	for _, p := range recent {
		created := p.CreatedAt.UTC()
		if trigger == "manual" && p.Trigger == "manual" && !created.IsZero() {
			if !st.hasManual || created.After(st.latestManual) {
				st.hasManual = true
				st.latestManual = created
			}
		}
		if created.After(st.dayAgo) {
			st.dailyCount++
			if !st.hasOldest || created.Before(st.oldestDaily) {
				st.hasOldest = true
				st.oldestDaily = created
			}
		}
	}
	if spender, ok := e.Budget.(interface{ Spent(string) int }); ok {
		for _, p := range recent {
			if !p.CreatedAt.UTC().After(st.dayAgo) {
				continue
			}
			st.spentTenths += spender.Spent("imp:" + p.ID)
		}
	}
	return st, nil
}

func (s *quotaState) manualRateError() *QuotaError {
	if !s.hasManual {
		return nil
	}
	elapsed := s.now.Sub(s.latestManual)
	if elapsed >= 0 && elapsed < s.manualWindow {
		return &QuotaError{Code: "self_improvement.rate_limited", RetryAfter: s.manualWindow - elapsed}
	}
	return nil
}

func (s *quotaState) capacityError() *QuotaError {
	if s.dailyCap > 0 && s.dailyCount >= s.dailyCap {
		retry := MaxDailyWindow
		if s.hasOldest {
			if d := s.oldestDaily.Add(MaxDailyWindow).Sub(s.now); d > 0 {
				retry = d
			}
		}
		return &QuotaError{Code: "self_improvement.daily_proposal_cap", RetryAfter: retry}
	}
	if s.dailyBudgetTenths > 0 && s.spentTenths >= s.dailyBudgetTenths {
		return &QuotaError{Code: "self_improvement.daily_budget_cap", RetryAfter: MaxDailyWindow}
	}
	return nil
}

func (s *quotaState) consumeProposal() { s.dailyCount++ }

// listRecentProposals pages the factory's proposals (newest first). Paging is
// bounded so a buggy store cannot loop forever.
func (e *Engine) listRecentProposals(ctx context.Context, factoryID string, now time.Time) ([]Proposal, error) {
	if e.Store == nil {
		return nil, errors.New("store unavailable")
	}
	out := []Proposal{}
	cursor := ""
	seenCursors := map[string]bool{}
	for page := 0; page < 20; page++ {
		items, next, err := e.Store.ListProposals(ctx, factoryID, "", "", cursor, 200)
		if err != nil {
			return nil, err
		}
		out = append(out, items...)
		if next == "" || len(items) == 0 || seenCursors[next] {
			break
		}
		seenCursors[next] = true
		cursor = next
	}
	return out, nil
}

// checkWorkerCooldown blocks a new proposal for (factory, worker) until the
// cooldown after the latest non-accepted terminal proposal has elapsed.
func (e *Engine) checkWorkerCooldown(ctx context.Context, factoryID, worker string, now time.Time) error {
	recent, err := e.listRecentProposals(ctx, factoryID, now)
	if err != nil {
		return err
	}
	cooldown := e.cooldown()
	want := WorkerKey(worker)
	for _, p := range recent {
		if WorkerKey(p.WorkerSlug) != want {
			continue
		}
		switch p.Status {
		case StatusRejected, StatusExpired, StatusFailed, StatusCancelled:
			closed := proposalClosedAt(p)
			if closed.IsZero() {
				continue
			}
			elapsed := now.Sub(closed)
			if elapsed < cooldown {
				retry := cooldown - elapsed
				if retry < 0 {
					retry = cooldown
				}
				return &QuotaError{Code: "self_improvement.cooldown_active", RetryAfter: retry}
			}
		}
	}
	return nil
}

func budgetTenthsFromUSD(usd float64) int {
	if usd <= 0 || math.IsNaN(usd) || math.IsInf(usd, 0) {
		return 0
	}
	return budget.TenthsFromUSD(usd)
}
