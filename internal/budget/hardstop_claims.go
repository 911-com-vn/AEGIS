package budget

import (
	"errors"
	"fmt"
	"sync"
	"time"
)

var (
	// ErrRegularRunBudgetExceeded is returned when a regular run (POST /api/v1/runs,
	// Agent Chat, MCP aegis_dispatch) would breach a workspace, principal, or
	// service_account ceiling (PRD §4.4 / M8.1 / 911-684).
	ErrRegularRunBudgetExceeded = errors.New("budget: BUDGET_EXCEEDED regular run hard-stop")

	// ErrStoppedByPerson is returned when auto-resume is attempted for a run
	// explicitly stopped by a human operator (stopped_by_person = true).
	ErrStoppedByPerson = errors.New("budget: cannot auto-resume run stopped_by_person")

	// ErrResumeAlreadyClaimed is returned to losing goroutines/replicas racing
	// to claim budget_resume_claims for the same (run_id, enforcement_version).
	ErrResumeAlreadyClaimed = errors.New("budget: resume already claimed for run")
)

// SingleCTEReserveBudgetSQL is the PG18-compatible single-round-trip data-modifying
// CTE guarded by xmin for optimistic concurrency control on principal/workspace
// spend ceilings (PaperClip PC-11 / M8.1).
const SingleCTEReserveBudgetSQL = `
WITH cur AS (
    SELECT id, spent_tenths, limit_tenths, xmin
    FROM principal_spend_limits
    WHERE id = $1
),
upd AS (
    UPDATE principal_spend_limits p
    SET spent_tenths = p.spent_tenths + $2,
        updated_at   = NOW()
    FROM cur
    WHERE p.id = cur.id
      AND p.xmin = cur.xmin
      AND p.spent_tenths + $2 <= p.limit_tenths
    RETURNING p.spent_tenths, p.limit_tenths
)
SELECT spent_tenths, limit_tenths FROM upd;
`

// HardStopRequest specifies the 3 hierarchical spend scopes checked atomically
// before admitting or charging a regular run.
type HardStopRequest struct {
	WorkspaceID               string
	WorkspaceLimitTenths      int64
	PrincipalID               string
	PrincipalLimitTenths      int64
	ServiceAccountID          string
	ServiceAccountLimitTenths int64
	AmountTenths              int64
}

// RegularRunHardStopGate enforces atomic all-or-nothing budget reservation
// across workspace, principal, and service_account ceilings so concurrent
// regular runs never overshoot any configured limit.
type RegularRunHardStopGate struct {
	mu      sync.Mutex
	wsSpent map[string]int64
	prSpent map[string]int64
	saSpent map[string]int64
}

// NewRegularRunHardStopGate creates an empty in-memory hard-stop gate.
func NewRegularRunHardStopGate() *RegularRunHardStopGate {
	return &RegularRunHardStopGate{
		wsSpent: make(map[string]int64),
		prSpent: make(map[string]int64),
		saSpent: make(map[string]int64),
	}
}

// Reserve checks all configured ceilings atomically and charges AmountTenths
// only if EVERY scope remains within its limit (all-or-nothing).
func (g *RegularRunHardStopGate) Reserve(req HardStopRequest) error {
	if req.AmountTenths <= 0 {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()

	if req.WorkspaceID != "" && req.WorkspaceLimitTenths > 0 {
		if g.wsSpent[req.WorkspaceID]+req.AmountTenths > req.WorkspaceLimitTenths {
			return fmt.Errorf("%w: workspace=%s limit=%d", ErrRegularRunBudgetExceeded, req.WorkspaceID, req.WorkspaceLimitTenths)
		}
	}
	if req.PrincipalID != "" && req.PrincipalLimitTenths > 0 {
		if g.prSpent[req.PrincipalID]+req.AmountTenths > req.PrincipalLimitTenths {
			return fmt.Errorf("%w: principal=%s limit=%d", ErrRegularRunBudgetExceeded, req.PrincipalID, req.PrincipalLimitTenths)
		}
	}
	if req.ServiceAccountID != "" && req.ServiceAccountLimitTenths > 0 {
		if g.saSpent[req.ServiceAccountID]+req.AmountTenths > req.ServiceAccountLimitTenths {
			return fmt.Errorf("%w: service_account=%s limit=%d", ErrRegularRunBudgetExceeded, req.ServiceAccountID, req.ServiceAccountLimitTenths)
		}
	}

	if req.WorkspaceID != "" {
		g.wsSpent[req.WorkspaceID] += req.AmountTenths
	}
	if req.PrincipalID != "" {
		g.prSpent[req.PrincipalID] += req.AmountTenths
	}
	if req.ServiceAccountID != "" {
		g.saSpent[req.ServiceAccountID] += req.AmountTenths
	}
	return nil
}

// Spent returns current accumulated spend across workspace, principal, and
// service_account scopes.
func (g *RegularRunHardStopGate) Spent(wsID, principalID, saID string) (ws, pr, sa int64) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.wsSpent[wsID], g.prSpent[principalID], g.saSpent[saID]
}

// EnforcementVersionState pairs enforcement_version with
// enforcement_delivered_version so BUDGET_EXCEEDED hard-stop signals are
// delivered to node-daemon strictly once per version bump.
type EnforcementVersionState struct {
	EnforcementVersion          int64
	EnforcementDeliveredVersion int64
}

// EnforcementTracker deduplicates BUDGET_EXCEEDED hard-stop dispatches per run.
type EnforcementTracker struct {
	mu   sync.Mutex
	runs map[string]*EnforcementVersionState
}

func NewEnforcementTracker() *EnforcementTracker {
	return &EnforcementTracker{runs: make(map[string]*EnforcementVersionState)}
}

// BumpEnforcement increments enforcement_version for runID and returns the new version.
func (t *EnforcementTracker) BumpEnforcement(runID string) int64 {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.runs[runID]
	if !ok {
		st = &EnforcementVersionState{}
		t.runs[runID] = st
	}
	st.EnforcementVersion++
	return st.EnforcementVersion
}

// TryClaimHardStopDelivery atomically checks whether enforcement_version >
// enforcement_delivered_version and marks it delivered so BUDGET_EXCEEDED is
// emitted strictly once per version bump.
func (t *EnforcementTracker) TryClaimHardStopDelivery(runID string) (int64, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	st, ok := t.runs[runID]
	if !ok || st.EnforcementVersion <= st.EnforcementDeliveredVersion {
		return 0, false
	}
	st.EnforcementDeliveredVersion = st.EnforcementVersion
	return st.EnforcementVersion, true
}

// ResumeClaim represents a winning row in budget_resume_claims.
type ResumeClaim struct {
	ID                 string
	RunID              string
	EnforcementVersion int64
	ClaimedBy          string
	StoppedByPerson    bool
	CreatedAt          time.Time
}

// ResumeClaimStore enforces single-winner auto-resume claiming and hard refusal
// for any run stopped by a person (stopped_by_person = true).
type ResumeClaimStore struct {
	mu     sync.Mutex
	claims map[string]ResumeClaim
}

func NewResumeClaimStore() *ResumeClaimStore {
	return &ResumeClaimStore{claims: make(map[string]ResumeClaim)}
}

// ClaimResume attempts to claim an auto-resume slot for (runID, enforcementVersion).
// Always fails closed if stoppedByPerson is true or if already claimed.
func (s *ResumeClaimStore) ClaimResume(runID, claimedBy string, enforcementVersion int64, stoppedByPerson bool) (ResumeClaim, error) {
	if stoppedByPerson {
		return ResumeClaim{}, ErrStoppedByPerson
	}
	key := fmt.Sprintf("%s#%d", runID, enforcementVersion)
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.claims[key]; exists {
		return ResumeClaim{}, ErrResumeAlreadyClaimed
	}
	claim := ResumeClaim{
		ID:                 "brc_" + key,
		RunID:              runID,
		EnforcementVersion: enforcementVersion,
		ClaimedBy:          claimedBy,
		StoppedByPerson:    false,
		CreatedAt:          time.Now().UTC(),
	}
	s.claims[key] = claim
	return claim, nil
}
