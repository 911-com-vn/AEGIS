// Package decisions keeps what was decided in a workspace, by whom and why,
// and hands the entries that fit a task to the agent that works on it.
//
// The log only grows. An outcome or a reversal is a new entry about the first.
package decisions

import (
	"cmp"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/factory/integration"
)

// Kinds of maker.
const (
	Human  = "human"
	Agent  = "agent"
	System = "system"
)

// Limits in bytes, which are never less than the characters the table counts.
const (
	MaxDecision = 1000
	MaxText     = 4000
	MaxLink     = 1000

	maxPerRun = 5
	maxBlock  = 2400 // bytes, about 800 tokens
)

var (
	// ErrAboutNotFound marks an entry about one that the workspace does not have.
	ErrAboutNotFound = errors.New("decision_not_found")
	ErrEmpty         = errors.New("decision_required")
)

// Entry is one row of decision_log.
type Entry struct {
	ID          int64     `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	FactoryID   string    `json:"factory_id"`
	WorkItemID  string    `json:"work_item_id"`
	About       int64     `json:"about,omitempty"`
	Decision    string    `json:"decision"`
	Reasoning   string    `json:"reasoning"`
	Context     string    `json:"context"`
	Outcome     string    `json:"outcome"`
	MadeByKind  string    `json:"made_by_kind"`
	MadeBy      string    `json:"made_by"`
	Link        string    `json:"link"`
	CreatedAt   time.Time `json:"created_at"`

	// Key makes an event that is told twice one entry. AboutKey names the first
	// entry by its key.
	Key      string `json:"-"`
	AboutKey string `json:"-"`
}

// Thread is an entry with everything that was said about it later.
type Thread struct {
	Entry
	Later []Entry `json:"later"`
}

// Maker tells the kind of a maker from its id.
func Maker(id string) (kind, by string) {
	switch id = strings.TrimSpace(id); {
	case id == "":
		return Human, "unknown"
	case strings.HasPrefix(id, "system") || strings.HasSuffix(id, "[bot]"):
		return System, id
	case strings.HasPrefix(id, "agt_") || strings.HasPrefix(id, "agent:"):
		return Agent, id
	}
	return Human, id
}

// clean removes secrets and keeps a text within its column.
func clean(s string, limit int) string {
	s = strings.TrimSpace(strings.ReplaceAll(strings.ToValidUTF8(s, ""), "\x00", ""))
	s, _, err := integration.ScrubOutbound(s)
	if err != nil {
		return "(left out: it contains a credential)"
	}
	return cut(s, limit)
}

func cut(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	return strings.ToValidUTF8(s[:limit-len("…")], "") + "…"
}

func (e Entry) cleaned() Entry {
	e.Decision, e.Reasoning = clean(e.Decision, MaxDecision), clean(e.Reasoning, MaxText)
	e.Context, e.Outcome = clean(e.Context, MaxText), clean(e.Outcome, MaxText)
	e.Link, e.MadeBy = clean(e.Link, MaxLink), clean(e.MadeBy, 200)
	return e
}

// common words say nothing about what a text is about; the second line is what
// the gateway itself writes in entries.
var common = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`the and for with that this from not are was were has have had but you your they its into when then than
		will can should must does did use used all any one two new add fix make made only more
		merged refused approved answered accepted pull request gate files stage factory work item main`) {
		m[w] = true
	}
	return m
}()

// words returns what a text names: 3 for a path or a file, 1 for a word.
func words(text string) map[string]int {
	out := map[string]int{}
	for _, w := range strings.FieldsFunc(strings.ToLower(text), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsMark(r) && !unicode.IsDigit(r) && !strings.ContainsRune("_./-", r)
	}) {
		w = strings.Trim(w, "./-")
		if len([]rune(w)) < 3 || common[w] || !strings.ContainsFunc(w, unicode.IsLetter) {
			continue
		}
		if len(w) > 3 && strings.ContainsAny(w, "./") {
			out[path.Base(w)] = 3
			continue
		}
		out[w] = max(out[w], 1)
	}
	return out
}

// pick chooses the threads that share a file, or two words, with the task:
// those of the factory first, then those that share more, then the newest.
func pick(all []Thread, factoryID string, task map[string]int) []Thread {
	type scored struct {
		Thread
		score int
	}
	var fit []scored
	for _, t := range all {
		said := t.Decision + "\n" + t.Reasoning + "\n" + t.Context + "\n" + t.Outcome
		why := t.Reasoning + t.Outcome
		for _, l := range t.Later {
			said += "\n" + l.Decision + "\n" + l.Reasoning + "\n" + l.Outcome
			why += l.Reasoning + l.Outcome
		}
		if why == "" {
			continue // nothing to learn from
		}
		n := 0
		for w, weight := range words(said) {
			n += min(weight, task[w])
		}
		if n >= 2 {
			fit = append(fit, scored{t, n})
		}
	}
	own := func(s scored) int {
		if s.FactoryID == factoryID {
			return 1
		}
		return 0
	}
	slices.SortFunc(fit, func(a, b scored) int {
		return cmp.Or(own(b)-own(a), b.score-a.score, cmp.Compare(b.ID, a.ID))
	})
	out := make([]Thread, 0, len(fit))
	for _, s := range fit {
		out = append(out, s.Thread)
	}
	return out
}

func line(e Entry, factoryID string) string {
	short := func(s string, limit int) string { return cut(strings.Join(strings.Fields(s), " "), limit) }
	where := "this factory"
	if e.FactoryID != factoryID {
		where = "another part of the workspace"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "#%d, %s, %s (%s), %s: %s", e.ID, e.CreatedAt.UTC().Format(time.DateOnly), short(e.MadeBy, 60), e.MadeByKind, where, short(e.Decision, 200))
	for _, f := range []struct{ name, text string }{{"Why", short(e.Reasoning, 250)}, {"Context", short(e.Context, 120)}, {"Outcome", short(e.Outcome, 120)}} {
		if f.text != "" {
			b.WriteString(" | " + f.name + ": " + f.text)
		}
	}
	return b.String()
}

// prompt renders the entries for an agent, at most maxPerRun of them and
// maxBlock bytes. A decision never goes without what came after it.
func prompt(fit []Thread, factoryID string) string {
	wrap := func(text string) string {
		return fence.Wrap("a list of decisions made earlier in this workspace, with who made them", text)
	}
	room, left := maxBlock-len(wrap("")), maxPerRun
	var out []string
	for _, t := range fit {
		later := t.Later[max(0, len(t.Later)-maxPerRun+1):]
		text := "- " + line(t.Entry, factoryID)
		for _, l := range later {
			text += "\n  later: " + line(l, factoryID)
		}
		if left < 1+len(later) || room < len(text)+1 {
			continue
		}
		left -= 1 + len(later)
		room -= len(text) + 1
		out = append(out, text)
	}
	if len(out) == 0 {
		return ""
	}
	return wrap(strings.Join(out, "\n"))
}
