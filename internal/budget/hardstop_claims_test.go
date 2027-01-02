package budget

import (
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestRegularRunHardStopGateZeroOvershoot20Goroutines(t *testing.T) {
	gate := NewRegularRunHardStopGate()
	const (
		goroutines   = 20
		chargeEach   = int64(15)
		ceilingLimit = int64(100) // allows at most 6 reservations (90 <= 100; 7th would be 105 > 100)
	)

	var admitted atomic.Int64
	var refused atomic.Int64
	var wg sync.WaitGroup
	wg.Add(goroutines)
	for i := 0; i < goroutines; i++ {
		go func() {
			defer wg.Done()
			err := gate.Reserve(HardStopRequest{
				WorkspaceID:               "ws_default",
				WorkspaceLimitTenths:      ceilingLimit,
				PrincipalID:               "usr_alice",
				PrincipalLimitTenths:      ceilingLimit,
				ServiceAccountID:          "sa_ci",
				ServiceAccountLimitTenths: ceilingLimit,
				AmountTenths:              chargeEach,
			})
			if err == nil {
				admitted.Add(1)
			} else if errors.Is(err, ErrRegularRunBudgetExceeded) {
				refused.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if admitted.Load() != 6 || refused.Load() != 14 {
		t.Fatalf("admitted=%d refused=%d, want 6 and 14", admitted.Load(), refused.Load())
	}
	ws, pr, sa := gate.Spent("ws_default", "usr_alice", "sa_ci")
	if ws > ceilingLimit || pr > ceilingLimit || sa > ceilingLimit || ws != 90 {
		t.Fatalf("overshoot or mismatch: ws=%d pr=%d sa=%d (limit=%d)", ws, pr, sa, ceilingLimit)
	}
}

func TestEnforcementTrackerEmitsOncePerVersion(t *testing.T) {
	tr := NewEnforcementTracker()
	if _, ok := tr.TryClaimHardStopDelivery("run_1"); ok {
		t.Fatal("should not emit before version bump")
	}

	v1 := tr.BumpEnforcement("run_1")
	if v1 != 1 {
		t.Fatalf("v1 = %d, want 1", v1)
	}
	gotV, ok := tr.TryClaimHardStopDelivery("run_1")
	if !ok || gotV != 1 {
		t.Fatalf("first delivery got (%d, %v), want (1, true)", gotV, ok)
	}
	// Second check for same version must NOT emit again.
	if _, ok := tr.TryClaimHardStopDelivery("run_1"); ok {
		t.Fatal("duplicate BUDGET_EXCEEDED emission for same enforcement_version")
	}

	// Next bump re-arms strictly once.
	v2 := tr.BumpEnforcement("run_1")
	gotV2, ok2 := tr.TryClaimHardStopDelivery("run_1")
	if !ok2 || gotV2 != v2 || v2 != 2 {
		t.Fatalf("second version delivery got (%d, %v), want (2, true)", gotV2, ok2)
	}
}

func TestResumeClaimStoreSingleWinnerAndStoppedByPersonRefusal(t *testing.T) {
	store := NewResumeClaimStore()

	// stopped_by_person=true must NEVER auto-resume.
	if _, err := store.ClaimResume("run_human_stop", "worker_1", 1, true); !errors.Is(err, ErrStoppedByPerson) {
		t.Fatalf("expected ErrStoppedByPerson, got %v", err)
	}

	// 10 concurrent claimants for the same (run_id, enforcement_version) -> strictly 1 winner.
	var winners, losers atomic.Int64
	var wg sync.WaitGroup
	wg.Add(10)
	for i := 0; i < 10; i++ {
		go func() {
			defer wg.Done()
			_, err := store.ClaimResume("run_budget_held", "worker", 1, false)
			if err == nil {
				winners.Add(1)
			} else if errors.Is(err, ErrResumeAlreadyClaimed) {
				losers.Add(1)
			} else {
				t.Errorf("unexpected error: %v", err)
			}
		}()
	}
	wg.Wait()

	if winners.Load() != 1 || losers.Load() != 9 {
		t.Fatalf("winners=%d losers=%d, want 1 and 9", winners.Load(), losers.Load())
	}

	if !strings.Contains(SingleCTEReserveBudgetSQL, "xmin") || !strings.Contains(SingleCTEReserveBudgetSQL, "WITH cur AS") {
		t.Fatal("SingleCTEReserveBudgetSQL must use single-CTE xmin guard")
	}
}
