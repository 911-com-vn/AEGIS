package memory

import (
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"
)

var guardBaseTime = time.Date(2027, 1, 2, 0, 0, 0, 0, time.UTC)

func newTestGuard(now *time.Time) *TombstoneGuard {
	return NewTombstoneGuard(func() time.Time { return *now })
}

func TestTombstoneGuard_BlocksStaleReAdd(t *testing.T) {
	now := guardBaseTime
	g := newTestGuard(&now)
	g.RecordDeletion("ws:alpha", "Deploy   uses PORT 8080")

	stale := g.CheckReAdd("ws:alpha", "deploy uses port 8080", now.Add(-72*time.Hour))
	if stale.Allowed || stale.Action != "reject_stale_tombstone" {
		t.Fatalf("stale re-add: got %+v, want reject_stale_tombstone", stale)
	}
	sameInstant := g.CheckReAdd("ws:alpha", "deploy uses port 8080", now)
	if sameInstant.Allowed {
		t.Fatalf("evidence at deletion time: got %+v, want reject_stale_tombstone", sameInstant)
	}
	if d := g.CheckReAdd("ws:beta", "deploy uses port 8080", now.Add(-72*time.Hour)); !d.Allowed {
		t.Fatalf("other scope: got %+v, want allow", d)
	}
	if d := g.CheckReAdd("ws:alpha", "deploy uses port 9090", now.Add(-72*time.Hour)); !d.Allowed {
		t.Fatalf("different text: got %+v, want allow", d)
	}
}

func TestTombstoneGuard_AllowsNewerEvidenceAndExpiredTombstone(t *testing.T) {
	now := guardBaseTime
	g := newTestGuard(&now)
	g.RecordDeletion("ws:alpha", "deploy uses port 8080")
	stale := now.Add(-time.Hour)

	if d := g.CheckReAdd("ws:alpha", "deploy uses port 8080", now.Add(time.Minute)); !d.Allowed {
		t.Fatalf("newer evidence: got %+v, want allow", d)
	}

	now = guardBaseTime.Add(14 * 24 * time.Hour)
	if d := g.CheckReAdd("ws:alpha", "deploy uses port 8080", stale); d.Allowed {
		t.Fatalf("at exactly 14 days: got %+v, want reject_stale_tombstone", d)
	}

	now = guardBaseTime.Add(14*24*time.Hour + time.Second)
	if d := g.CheckReAdd("ws:alpha", "deploy uses port 8080", stale); !d.Allowed {
		t.Fatalf("after 14 days: got %+v, want allow", d)
	}
}

func TestDetectNumbersConflict(t *testing.T) {
	tests := []struct {
		name         string
		oldText      string
		newText      string
		wantConflict bool
		wantOld      []string
		wantNew      []string
	}{
		{"port", "gateway listens on port 8080", "gateway listens on port 9090", true, []string{"8080"}, []string{"9090"}},
		{"timeout", "request timeout is 30s", "requests time out after 5m", true, []string{"30s"}, []string{"5m"}},
		{"timeout same", "request timeout is 30s", "the request timeout is 30s", false, []string{"30s"}, []string{"30s"}},
		{"timeout alias", "timeout 30sec", "timeout 30s", false, []string{"30s"}, []string{"30s"}},
		{"currency", "monthly budget is $100", "monthly budget is $250", true, []string{"$100"}, []string{"$250"}},
		{"currency thousands", "budget $1,000", "budget $1000", false, []string{"$1000"}, []string{"$1000"}},
		{"percent", "coverage is 95%", "coverage is 90%", true, []string{"95%"}, []string{"90%"}},
		{"version", "release v2.4", "release v2.5", true, []string{"2.4"}, []string{"2.5"}},
		{"version prefix", "release v2.4.1", "release 2.4.1", false, []string{"2.4.1"}, []string{"2.4.1"}},
		{"standalone", "retries 3", "retries 5", true, []string{"3"}, []string{"5"}},
		{"unit dropped", "timeout 30s", "timeout 30", true, []string{"30s"}, []string{"30"}},
		{"number added", "deploy the gateway", "deploy the gateway on port 8080", true, nil, []string{"8080"}},
		{"no numbers", "deploy the gateway", "the gateway should be deployed", false, nil, nil},
		{"rewording keeps numbers", "port 8080, 30s timeout, 95% uptime, $100/mo", "uptime 95% with a 30s timeout on port 8080 for $100/mo", false, []string{"$100", "30s", "8080", "95%"}, []string{"$100", "30s", "8080", "95%"}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			conflict, oldNums, newNums := DetectNumbersConflict(tc.oldText, tc.newText)
			if conflict != tc.wantConflict {
				t.Errorf("conflict = %v, want %v (old=%v new=%v)", conflict, tc.wantConflict, oldNums, newNums)
			}
			if !slices.Equal(oldNums, tc.wantOld) {
				t.Errorf("oldNums = %v, want %v", oldNums, tc.wantOld)
			}
			if !slices.Equal(newNums, tc.wantNew) {
				t.Errorf("newNums = %v, want %v", newNums, tc.wantNew)
			}
		})
	}
}

func TestEvaluateRewrite_NumbersConflict(t *testing.T) {
	now := guardBaseTime
	g := newTestGuard(&now)
	existing := "gateway listens on port 8080 with a 30s timeout"

	d := g.EvaluateRewrite("ws:alpha", existing, "gateway listens on port 9090 with a 30s timeout", now)
	if d.Allowed || d.Action != "propose_numbers_conflict" {
		t.Fatalf("changed port: got %+v, want propose_numbers_conflict", d)
	}
	if !slices.Equal(d.OldNumbers, []string{"30s", "8080"}) || !slices.Equal(d.NewNumbers, []string{"30s", "9090"}) {
		t.Fatalf("numbers: old=%v new=%v", d.OldNumbers, d.NewNumbers)
	}

	ok := g.EvaluateRewrite("ws:alpha", existing, "The gateway uses port 8080 and times out after 30s", now)
	if !ok.Allowed || ok.Action != "allow" {
		t.Fatalf("rewording: got %+v, want allow", ok)
	}
}

func TestEvaluateRewrite_TombstoneTakesPrecedence(t *testing.T) {
	now := guardBaseTime
	g := newTestGuard(&now)
	proposed := "gateway listens on port 9090 with a 30s timeout"
	g.RecordDeletion("ws:alpha", proposed)

	d := g.EvaluateRewrite("ws:alpha", "gateway listens on port 8080 with a 30s timeout", proposed, now.Add(-time.Hour))
	if d.Allowed || d.Action != "reject_stale_tombstone" {
		t.Fatalf("got %+v, want reject_stale_tombstone", d)
	}
}

func TestTombstoneGuard_ConcurrentAccess(t *testing.T) {
	now := guardBaseTime
	g := newTestGuard(&now)
	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Go(func() {
			text := fmt.Sprintf("memory entry %d on port %d", i, 8000+i)
			g.RecordDeletion("ws:alpha", text)
			if d := g.CheckReAdd("ws:alpha", text, now.Add(-time.Hour)); d.Allowed {
				t.Errorf("entry %d: got %+v, want reject_stale_tombstone", i, d)
			}
		})
	}
	wg.Wait()
}
