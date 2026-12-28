package automation

import (
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
)

type fakeLocker struct {
	mu   sync.Mutex
	keys map[string]bool
}

func (l *fakeLocker) Acquire(_ context.Context, key string, _ time.Duration) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.keys == nil {
		l.keys = map[string]bool{}
	}
	if l.keys[key] {
		return false, nil
	}
	l.keys[key] = true
	return true, nil
}

func f19CronRow(id string) FactoryAutomation {
	return FactoryAutomation{
		ID: id, FactoryID: "fac_f19", WorkspaceID: "ws_f19", Enabled: true,
		TriggerSpec: map[string]any{
			"provider": "schedule", "event": "cron_fired",
			"schedule": map[string]any{"name": "nightly", "cron": "0 2 * * *"},
		},
	}
}

func TestCronTickUTCOccurrenceAndLock(t *testing.T) {
	// 02:00:10 UTC -> scheduled 02:00:00 UTC, timely.
	now := time.Date(2026, 12, 22, 2, 0, 10, 0, time.UTC)
	store := NewMemoryCronStore(f19CronRow("aut_f19_cron"))
	locker := &fakeLocker{}
	created := []string{}
	create := func(_ context.Context, a FactoryAutomation, occ string, at time.Time) error {
		if !at.Equal(time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)) {
			t.Errorf("scheduledAt=%v, want 02:00 UTC", at)
		}
		created = append(created, occ)
		return nil
	}
	n, err := CronTick(context.Background(), store, create, locker, now)
	if err != nil || n != 1 {
		t.Fatalf("first tick: n=%d err=%v", n, err)
	}
	wantOcc := "aut_f19_cron:" + strconv.FormatInt(time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC).Unix(), 10)
	if len(created) != 1 || created[0] != wantOcc {
		t.Fatalf("created=%v (want %s)", created, wantOcc)
	}
	// Repeat tick in the same minute: CAS + occurrence idempotency -> no fire.
	n, err = CronTick(context.Background(), store, create, locker, now)
	if err != nil || n != 0 || len(created) != 1 {
		t.Fatalf("repeat tick: n=%d err=%v created=%v", n, err, created)
	}
}

func TestCronTickMissedTickSkip(t *testing.T) {
	// 04:00 UTC, last scheduled 02:00 UTC -> 2h late: skip, no backfill.
	now := time.Date(2026, 12, 22, 4, 0, 5, 0, time.UTC)
	store := NewMemoryCronStore(f19CronRow("aut_f19_cron"))
	locker := &fakeLocker{}
	calls := 0
	create := func(context.Context, FactoryAutomation, string, time.Time) error {
		calls++
		return nil
	}
	n, err := CronTick(context.Background(), store, create, locker, now)
	if err != nil || n != 0 || calls != 0 {
		t.Fatalf("missed tick should not backfill: n=%d calls=%d err=%v", n, calls, err)
	}
}

func TestCronTickAdmissionThrottling(t *testing.T) {
	now := time.Date(2026, 12, 22, 2, 0, 5, 0, time.UTC)
	admission := integration.NewAdmission(1, 2*time.Second)
	rel, err := admission.Acquire(context.Background(), "ws_f19")
	if err != nil {
		t.Fatal(err)
	}
	defer rel()
	store := NewMemoryCronStore(f19CronRow("aut_f19_cron"))
	_, err = CronTick(context.Background(), store,
		func(context.Context, FactoryAutomation, string, time.Time) error { return nil },
		NoopLocker{}, now, WithCronAdmission(admission, "github", "usr_alice"))
	if !errors.Is(err, integration.ErrAdmissionThrottled) {
		t.Fatalf("expected ErrAdmissionThrottled, got %v", err)
	}
	if admission.ThrottledCount() != 1 {
		t.Fatalf("throttled count=%d", admission.ThrottledCount())
	}
}

func TestNextDueAtAndLegacyIntervalUntouched(t *testing.T) {
	after := time.Date(2026, 12, 22, 1, 0, 0, 0, time.UTC)
	due, err := NextDueAt(map[string]any{
		"schedule": map[string]any{"cron": "0 2 * * *"},
	}, after)
	if err != nil || due == nil || !due.Equal(time.Date(2026, 12, 22, 2, 0, 0, 0, time.UTC)) {
		t.Fatalf("NextDueAt=%v err=%v", due, err)
	}
	a := Automation{ID: "aut_legacy", Enabled: true, Trigger: Trigger{Kind: TriggerInterval, IntervalSeconds: 60}}
	if !DueForFire(a, after) || OccurrenceID(a, after) == "" {
		t.Fatal("legacy interval DueForFire/OccurrenceID regressed")
	}
}

func TestScheduledBeforeFindsFrequentAndRareSchedules(t *testing.T) {
	now := time.Date(2026, 12, 28, 18, 7, 30, 0, time.UTC)
	for expr, want := range map[string]string{
		"* * * * *":   "2026-12-28T18:07:00Z 2026-12-28T18:08:00Z",
		"*/5 * * * *": "2026-12-28T18:05:00Z 2026-12-28T18:10:00Z",
		"23 18 * * *": "2026-12-27T18:23:00Z 2026-12-28T18:23:00Z",
		"0 0 1 * *":   "2026-12-01T00:00:00Z 2027-01-01T00:00:00Z",
		"0 0 29 2 *":  "", // the last leap day is too long ago
		"@yearly":     "2026-01-01T00:00:00Z 2027-01-01T00:00:00Z",
	} {
		sched, err := ParseCronExpression(expr)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if prev, next, ok := ScheduledBefore(sched, now); ok {
			got = prev.Format(time.RFC3339) + " " + next.Format(time.RFC3339)
		}
		if got != want {
			t.Errorf("%s: %q, want %q", expr, got, want)
		}
	}
}

// The gateway ticks once a minute, at whatever second it started. No schedule
// may be lost because of that, whatever delay its spread adds.
func TestCronTickLosesNoOccurrence(t *testing.T) {
	at := time.Date(2026, 12, 28, 18, 23, 0, 0, time.UTC)
	for i := range 40 {
		id := "aut_" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		for phase := range 60 {
			store := &onceCronStore{a: FactoryAutomation{ID: id, Enabled: true, TriggerSpec: map[string]any{"schedule": map[string]any{"cron": "23 18 * * *"}}}}
			fired := 0
			for minute := -2; minute <= 3; minute++ {
				now := at.Add(time.Duration(minute)*time.Minute + time.Duration(phase)*time.Second)
				n, err := CronTick(t.Context(), store, func(context.Context, FactoryAutomation, string, time.Time) error { return nil }, nil, now, WithCronSpread(15*time.Second))
				if err != nil {
					t.Fatal(err)
				}
				fired += n
			}
			if fired != 1 {
				t.Fatalf("%s, ticking at second %d: fired %d times", id, phase, fired)
			}
		}
	}
}

type onceCronStore struct{ a FactoryAutomation }

func (s *onceCronStore) ListCron(context.Context) ([]FactoryAutomation, error) {
	return []FactoryAutomation{s.a}, nil
}

func (s *onceCronStore) MarkFiredIfAbsent(_ context.Context, _, occ string, _ time.Time) (bool, error) {
	won := s.a.LastOccurrence != occ
	s.a.LastOccurrence = occ
	return won, nil
}
