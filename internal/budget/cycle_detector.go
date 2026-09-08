package budget

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"regexp"
	"strings"
	"sync"
)

// ErrCycleDetected is returned when the same (task_id, node_id, engine,
// normalized(prompt)) fingerprint appears for the third time within a
// 24h TTL window. Callers MUST respond 409 with the previous cycles.
var ErrCycleDetected = errors.New("budget: cycle detected (3rd repeat)")

// fillerRe removes common stop words (a, an, the, …) per spec §F6.4.
// Listing them once and replacing with a single space keeps word
// boundaries intact for the whitespace collapse that follows.
var fillerRe = regexp.MustCompile(`\b(a|an|the|of|in|on|at|to|for|and|or|is|are|be)\b`)

// Fingerprint is the three input keys for cycle hashing.
type Fingerprint struct {
	NodeID, Engine, TaskID string
}

// NormalizePrompt per spec §F6.4:
//  1. lowercase
//  2. strip filler words (a, an, the, of, in, on, at, to, for, and,
//     or, is, are, be)
//  3. collapse runs of whitespace to a single space
//
// The output is the entropy-bearing input to the SHA-256 hash; the
// detector does NOT hash the original (unnormalized) prompt.
func NormalizePrompt(s string) string {
	s = strings.ToLower(s)
	s = fillerRe.ReplaceAllString(s, " ")
	s = whitespaceRe.ReplaceAllString(s, " ")
	return strings.TrimSpace(s)
}

var whitespaceRe = regexp.MustCompile(`\s+`)

func hash(nodeID, engine, prompt string) string {
	h := sha256.New()
	h.Write([]byte(nodeID + "|" + engine + "|" + prompt))
	return hex.EncodeToString(h.Sum(nil))
}

// CycleDetector counts the number of times each fingerprint has been
// seen for a given task_id and rejects on the 3rd occurrence.
type CycleDetector interface {
	Register(ctx context.Context, fp Fingerprint, prompt string) error
}

type inMemDetector struct {
	mu    sync.Mutex
	count map[string]int
}

// NewInMemoryCycleDetector returns a dev CycleDetector backed by
// process memory. Production deployments use NewRedisCycleDetector.
func NewInMemoryCycleDetector() CycleDetector {
	return &inMemDetector{count: map[string]int{}}
}

func (c *inMemDetector) Register(_ context.Context, fp Fingerprint, prompt string) error {
	key := fp.TaskID + ":" + hash(fp.NodeID, fp.Engine, NormalizePrompt(prompt))
	c.mu.Lock()
	defer c.mu.Unlock()
	c.count[key]++
	if c.count[key] >= 3 {
		return ErrCycleDetected
	}
	return nil
}
