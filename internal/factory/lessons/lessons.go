// Package lessons keeps what a factory learned from the outcome of its work.
//
// A lesson is made only from something that happened outside the agent: a person
// refused, corrected or reverted a change, or the harness refused it again and
// again. A person approves it before any agent sees it, and its effect is
// measured against work items that go without.
package lessons

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/integration"
)

// States of a lesson.
const (
	Candidate = "candidate" // waits for a person
	Active    = "active"    // given to agents
	Retired   = "retired"
)

// Kinds say what a lesson was made from.
const (
	Rejected  = "rejected"
	Corrected = "corrected"
	Reverted  = "reverted"
	Stuck     = "stuck"
	Solved    = "solved" // work that failed first, and then was merged and held
)

const (
	maxText     = 600
	maxEvidence = 4000
	maxFiles    = 50
	maxPerRun   = 5
	maxBlock    = 3000 // bytes, about 1000 tokens
	// EnoughUses is when the numbers of a lesson begin to mean something.
	EnoughUses = 20
)

// ErrNotFound marks a lesson that does not exist in the factory.
var ErrNotFound = errors.New("lesson_not_found")

// Lesson is one row of factory_lessons with its numbers.
type Lesson struct {
	ID          string     `json:"id"`
	WorkspaceID string     `json:"workspace_id"`
	FactoryID   string     `json:"factory_id"`
	State       string     `json:"state"`
	Kind        string     `json:"kind"`
	Text        string     `json:"lesson"`
	WorkItemID  string     `json:"work_item_id"`
	EvidenceURL string     `json:"evidence_url"`
	Evidence    string     `json:"evidence"`
	Files       []string   `json:"files"`
	DecidedBy   string     `json:"decided_by,omitempty"`
	DecidedAt   *time.Time `json:"decided_at,omitempty"`
	CreatedAt   time.Time  `json:"created_at"`
	Stats       Stats      `json:"stats"`
	// RetireProposed is why the curator asks a person to retire it, or "".
	RetireProposed string `json:"retire_proposed,omitempty"`
	// MergedInto is the lesson with the same text that took this one over.
	MergedInto string `json:"merged_into,omitempty"`
}

// Stats compares runs that got a lesson with runs that went without it. A run
// counts as passed if the harness accepted its work.
type Stats struct {
	Uses          int `json:"uses"`
	Passed        int `json:"passed"`
	HeldOut       int `json:"held_out"`
	HeldOutPassed int `json:"held_out_passed"`
	MergedItems   int `json:"merged_items"`
}

// Advice says what the numbers suggest: "", "retire" or "promote".
func (s Stats) Advice() string {
	rate := func(n, of int) float64 { return float64(n) / float64(max(of, 1)) }
	if s.Uses >= EnoughUses && s.HeldOut > 0 && rate(s.Passed, s.Uses) <= rate(s.HeldOutPassed, s.HeldOut) {
		return "retire"
	}
	if s.MergedItems >= 3 {
		return "promote"
	}
	return ""
}

// Store keeps lessons; PostgresStore in production.
type Store interface {
	Add(ctx context.Context, l Lesson, dedupeKey string) error
	Active(ctx context.Context, factoryID string) ([]Lesson, error)
	RecordUses(ctx context.Context, lessonIDs []string, stageRunID, workItemID string, heldOut bool) error
}

func cut(s string, limit int) string {
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit-3], "") + "…"
	}
	return s
}

// Capture stores a lesson that waits for approval. The same event is stored once.
func Capture(ctx context.Context, st Store, l Lesson) error {
	clean := func(s string, limit int) string {
		s, _, err := integration.ScrubOutbound(strings.ToValidUTF8(strings.TrimSpace(s), ""))
		if err != nil {
			return ""
		}
		return cut(s, limit)
	}
	l.Text, l.Evidence = clean(l.Text, maxText), clean(l.Evidence, maxEvidence)
	if l.Text == "" {
		return nil
	}
	if len(l.Files) > maxFiles {
		l.Files = l.Files[:maxFiles]
	}
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return err
	}
	l.ID, l.State = "les_"+hex.EncodeToString(b[:]), Candidate
	sum := sha256.Sum256([]byte(l.Kind + "\x00" + l.WorkItemID + "\x00" + l.Text))
	return st.Add(ctx, l, hex.EncodeToString(sum[:12]))
}

// pick chooses the lessons that fit a task: those about files, directories or
// tests that the task names, then the newest.
func pick(all []Lesson, task string) []Lesson {
	score := func(l Lesson) int {
		n := 0
		for _, f := range l.Files {
			if strings.Contains(task, f) || strings.Contains(task, path.Base(f)) {
				n += 3
			} else if dir := path.Dir(f); dir != "." && strings.Contains(task, dir) {
				n++
			}
		}
		return n
	}
	out := slices.Clone(all)
	slices.SortStableFunc(out, func(a, b Lesson) int {
		if d := score(b) - score(a); d != 0 {
			return d
		}
		return b.CreatedAt.Compare(a.CreatedAt)
	})
	size := 0
	for i, l := range out {
		if size += len(l.Text) + 40; i == maxPerRun || size > maxBlock {
			return out[:i]
		}
	}
	return out
}

// heldOut leaves one work item in five without lessons, always the same ones.
func heldOut(workItemID string) bool {
	h := fnv.New32a()
	_, _ = h.Write([]byte(workItemID))
	return h.Sum32()%5 == 0
}

// ForRun returns the lessons for the prompt of a run, and records who got them.
// Only runs whose work the harness checks are counted.
func ForRun(ctx context.Context, st Store, factoryID, workItemID, stageRunID, task string, counted bool) (string, error) {
	all, err := st.Active(ctx, factoryID)
	if err != nil || len(all) == 0 {
		return "", err
	}
	chosen := pick(all, task)
	without := heldOut(workItemID)
	if counted {
		ids := make([]string, 0, len(chosen))
		for _, l := range chosen {
			ids = append(ids, l.ID)
		}
		if err := st.RecordUses(ctx, ids, stageRunID, workItemID, without); err != nil {
			return "", err
		}
	}
	if without {
		return "", nil
	}
	var b strings.Builder
	b.WriteString("Lessons from earlier work in this repository, approved by a person. Apply those that fit:\n")
	for _, l := range chosen {
		fmt.Fprintf(&b, "- [%s] %s\n", l.ID, strings.Join(strings.Fields(l.Text), " "))
	}
	return b.String(), nil
}
