package lessons

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type memStore struct {
	added  []Lesson
	keys   []string
	active []Lesson
	uses   []string
	held   bool
}

func (m *memStore) Add(_ context.Context, l Lesson, key string) error {
	m.added, m.keys = append(m.added, l), append(m.keys, key)
	return nil
}
func (m *memStore) Active(context.Context, string) ([]Lesson, error) { return m.active, nil }
func (m *memStore) RecordUses(_ context.Context, ids []string, _, _ string, held bool) error {
	m.uses, m.held = ids, held
	return nil
}

func TestCaptureWaitsForAPerson(t *testing.T) {
	st := &memStore{}
	l := Lesson{Kind: Rejected, WorkItemID: "wi_1", State: Active, Text: " Use the token ghp_" + strings.Repeat("a1", 18) + " " + strings.Repeat("é", 1000)}
	for range 2 {
		if err := Capture(t.Context(), st, l); err != nil {
			t.Fatal(err)
		}
	}
	got := st.added[0]
	if got.State != Candidate || strings.Contains(got.Text, "ghp_") || len(got.Text) > maxText || st.keys[0] != st.keys[1] {
		t.Fatalf("lesson = %+v, keys = %v", got, st.keys)
	}
	if err := Capture(t.Context(), st, Lesson{Text: "  "}); err != nil || len(st.added) != 2 {
		t.Error("an event without a reason teaches nothing")
	}
}

func TestLessonsThatFitComeFirst(t *testing.T) {
	st := &memStore{}
	for i := range 20 {
		st.active = append(st.active, Lesson{ID: fmt.Sprint("new", i), Text: "x", CreatedAt: time.Unix(int64(100+i), 0)})
	}
	st.active = append(st.active, Lesson{ID: "fits", Text: "Close\nthe rows.", Files: []string{"internal/queue/worker.go"}, CreatedAt: time.Unix(1, 0)})
	item := "wi_with"
	for heldOut(item) {
		item += "x"
	}
	block, err := ForRun(t.Context(), st, "f", item, "sr", "worker.go:12 fails", true)
	if err != nil || len(st.uses) != maxPerRun || st.uses[0] != "fits" || st.uses[1] != "new19" || st.held {
		t.Fatalf("err = %v, uses = %v, held = %v", err, st.uses, st.held)
	}
	if !strings.Contains(block, "- [fits] Close the rows.\n") {
		t.Errorf("block:\n%s", block)
	}

	// The same choice is recorded for an item that goes without.
	for !heldOut(item) {
		item += "y"
	}
	block, err = ForRun(t.Context(), st, "f", item, "sr", "worker.go:12 fails", true)
	if err != nil || block != "" || !st.held || st.uses[0] != "fits" {
		t.Fatalf("err = %v, block = %q, uses = %v", err, block, st.uses)
	}
	st.uses = nil
	if _, err := ForRun(t.Context(), st, "f", item, "sr", "", false); err != nil || st.uses != nil {
		t.Error("a run that is not checked is not counted")
	}
}

func TestOneInFiveGoesWithout(t *testing.T) {
	n := 0
	for i := range 5000 {
		if heldOut(fmt.Sprint("wi_", i)) {
			n++
		}
	}
	if n < 850 || n > 1150 {
		t.Errorf("%d of 5000 are held out", n)
	}
}

func TestAdvice(t *testing.T) {
	for _, tc := range []struct {
		s    Stats
		want string
	}{
		{Stats{Uses: 5, Passed: 0, HeldOut: 5, HeldOutPassed: 5}, ""},
		{Stats{Uses: 20, Passed: 10, HeldOut: 4, HeldOutPassed: 2}, "retire"},
		{Stats{Uses: 20, Passed: 15, HeldOut: 4, HeldOutPassed: 2, MergedItems: 3}, "promote"},
		{Stats{Uses: 40, Passed: 1}, ""},
	} {
		if got := tc.s.Advice(); got != tc.want {
			t.Errorf("%+v: %q, want %q", tc.s, got, tc.want)
		}
	}
}
