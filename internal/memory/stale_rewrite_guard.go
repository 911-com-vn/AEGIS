package memory

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// DefaultTombstoneTTL is how long a recorded deletion keeps blocking stale re-adds.
const DefaultTombstoneTTL = 14 * 24 * time.Hour

// Actions reported in ReAddDecision.Action.
const (
	ActionAllow                  = "allow"
	ActionRejectStaleTombstone   = "reject_stale_tombstone"
	ActionProposeNumbersConflict = "propose_numbers_conflict"
)

// ReAddDecision is the verdict of a tombstone / numbers-conflict check.
type ReAddDecision struct {
	Allowed    bool
	Action     string
	Reason     string
	OldNumbers []string
	NewNumbers []string
}

// TombstoneGuard refuses to re-add deleted memory text whose evidence is not
// newer than the deletion. The zero value is usable; Now and TTL are injectable.
type TombstoneGuard struct {
	Now func() time.Time // nil means time.Now
	TTL time.Duration    // zero means DefaultTombstoneTTL

	mu         sync.Mutex
	tombstones map[string]time.Time // scopeKey \x00 semantic hash -> deletedAt
}

// NewTombstoneGuard returns a guard with the default 14-day TTL; nil now means time.Now.
func NewTombstoneGuard(now func() time.Time) *TombstoneGuard {
	return &TombstoneGuard{Now: now, TTL: DefaultTombstoneTTL}
}

func (g *TombstoneGuard) clock() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// tombstoneKey folds case and collapses whitespace, so a reworded copy of a
// deleted entry maps to the same tombstone within its scope.
func tombstoneKey(scopeKey, text string) string {
	sum := sha256.Sum256([]byte(strings.Join(strings.Fields(strings.ToLower(text)), " ")))
	return scopeKey + "\x00" + hex.EncodeToString(sum[:])
}

// RecordDeletion stores a tombstone for canonicalText under scopeKey.
func (g *TombstoneGuard) RecordDeletion(scopeKey, canonicalText string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.tombstones == nil {
		g.tombstones = make(map[string]time.Time)
	}
	g.tombstones[tombstoneKey(scopeKey, canonicalText)] = g.clock()
}

// CheckReAdd rejects candidateText when it matches an active tombstone in
// scopeKey and evidenceTime is not after the deletion; anything else is allowed.
func (g *TombstoneGuard) CheckReAdd(scopeKey, candidateText string, evidenceTime time.Time) ReAddDecision {
	g.mu.Lock()
	defer g.mu.Unlock()
	deletedAt, ok := g.tombstones[tombstoneKey(scopeKey, candidateText)]
	ttl := g.TTL
	if ttl <= 0 {
		ttl = DefaultTombstoneTTL
	}
	switch {
	case !ok:
		return ReAddDecision{Allowed: true, Action: ActionAllow, Reason: "no_tombstone"}
	case evidenceTime.After(deletedAt):
		return ReAddDecision{Allowed: true, Action: ActionAllow, Reason: "newer_evidence"}
	case g.clock().Sub(deletedAt) > ttl:
		return ReAddDecision{Allowed: true, Action: ActionAllow, Reason: "tombstone_expired"}
	}
	return ReAddDecision{Allowed: false, Action: ActionRejectStaleTombstone,
		Reason: "candidate matches a deletion and its evidence is not newer than that deletion"}
}

// EvaluateRewrite applies the tombstone check to proposedText, then refuses a
// silent overwrite when the quantitative values of existingText and proposedText
// differ, so that a human reviews the change instead.
func (g *TombstoneGuard) EvaluateRewrite(scopeKey, existingText, proposedText string, evidenceTime time.Time) ReAddDecision {
	if d := g.CheckReAdd(scopeKey, proposedText, evidenceTime); !d.Allowed {
		return d
	}
	conflict, oldNums, newNums := DetectNumbersConflict(existingText, proposedText)
	if conflict {
		return ReAddDecision{Allowed: false, Action: ActionProposeNumbersConflict,
			Reason: "quantitative values changed; human review required", OldNumbers: oldNums, NewNumbers: newNums}
	}
	return ReAddDecision{Allowed: true, Action: ActionAllow, Reason: "no_numbers_conflict"}
}

// quantityTokenRe matches, in priority order: currency, percentage, duration,
// version and standalone number.
var quantityTokenRe = regexp.MustCompile(`(?i)` +
	`([$€£¥]\d{1,3}(?:,\d{3})+(?:\.\d+)?|[$€£¥]\d+(?:\.\d+)?)` +
	`|(\d+(?:\.\d+)?%)` +
	`|(\d+(?:\.\d+)?(?:ns|us|µs|ms|secs?|s|mins?|m|hrs?|h))` +
	`|(v?\d+(?:\.\d+)+(?:-[0-9a-z]+(?:[.-][0-9a-z]+)*)?|v?\d+(?:\.\d+)?)`)

var durationUnitAliases = map[string]string{
	"sec": "s", "secs": "s", "min": "m", "mins": "m", "hr": "h", "hrs": "h",
}

func isWordByte(b byte) bool {
	return b == '_' || (b >= '0' && b <= '9') || (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}

func normalizeDuration(tok string) string {
	tok = strings.ToLower(tok)
	i := strings.IndexFunc(tok, func(r rune) bool { return r != '.' && (r < '0' || r > '9') })
	unit := tok[i:]
	if alias, ok := durationUnitAliases[unit]; ok {
		unit = alias
	}
	return tok[:i] + unit
}

// extractQuantities returns the sorted, de-duplicated normalized quantitative
// tokens of text. Tokens glued to a word (sha256, x86) are ignored.
func extractQuantities(text string) []string {
	seen := make(map[string]struct{})
	for _, m := range quantityTokenRe.FindAllStringSubmatchIndex(text, -1) {
		start, end := m[0], m[1]
		currency := m[2] >= 0
		if !currency && start > 0 && isWordByte(text[start-1]) {
			continue
		}
		if end < len(text) && isWordByte(text[end]) {
			continue
		}
		var tok string
		switch {
		case currency:
			tok = strings.ReplaceAll(strings.ToLower(text[m[2]:m[3]]), ",", "")
		case m[4] >= 0:
			tok = strings.ToLower(text[m[4]:m[5]])
		case m[6] >= 0:
			tok = normalizeDuration(text[m[6]:m[7]])
		default:
			tok = strings.TrimPrefix(strings.ToLower(text[m[8]:m[9]]), "v")
		}
		seen[tok] = struct{}{}
	}
	return slices.Sorted(maps.Keys(seen))
}

// DetectNumbersConflict reports whether oldText and newText differ in their set
// of quantitative tokens, with the sorted tokens of each side. A token keeps its
// unit, so "30s" and "30" differ, while "v2.4" and "2.4" match.
func DetectNumbersConflict(oldText, newText string) (conflict bool, oldNums []string, newNums []string) {
	oldNums = extractQuantities(oldText)
	newNums = extractQuantities(newText)
	return !slices.Equal(oldNums, newNums), oldNums, newNums
}
