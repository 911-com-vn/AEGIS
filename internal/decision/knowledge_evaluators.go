package decision

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

// RerankCandidate is a single snippet, memory, or lesson to score against a query.
type RerankCandidate struct {
	ID     string `json:"id"`
	Source string `json:"source,omitempty"`
	Text   string `json:"text"`
}

// RerankScore holds the calibrated 0..1 relevance score for one candidate.
type RerankScore struct {
	ID         string  `json:"id"`
	Score      float64 `json:"score"` // normalized 0.0 .. 1.0
	Confidence float64 `json:"confidence"`
}

// RerankSnippets scores up to 50 candidate snippets against query in ONE Gemini
// Decision 2 call (~170ms, zero output tokens). Returns (nil, false) when
// disabled, sovereign, or unavailable so callers fall back to WeightedRerank.
func (c *Client) RerankSnippets(ctx context.Context, sovereign bool, query string, candidates []RerankCandidate) ([]RerankScore, bool) {
	if len(candidates) == 0 || !c.Enabled() || sovereign || strings.TrimSpace(query) == "" {
		return nil, false
	}
	limit := len(candidates)
	if limit > 50 {
		limit = 50
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "QUERY:\n%s\n\nCANDIDATE_SNIPPETS:\n", strings.TrimSpace(query))
	qs := make(map[string]Question, limit)
	levels := []string{
		"0: Irrelevant to the query.",
		"1: Tangentially related background only.",
		"2: Helpful supporting context or related convention.",
		"3: Directly answers the query or matches exact target code/rule.",
	}
	for i := 0; i < limit; i++ {
		txt := strings.TrimSpace(candidates[i].Text)
		if len(txt) > 1500 {
			txt = txt[:1500]
		}
		fmt.Fprintf(&sb, "\n### Snippet #%d (id=%s source=%s)\n%s\n", i, candidates[i].ID, candidates[i].Source, txt)
		qs[fmt.Sprintf("rel_%d", i)] = NewScoreQuestion(
			fmt.Sprintf("Rate how directly relevant Snippet #%d is for answering or executing QUERY.", i),
			levels,
		)
	}
	resp, err := c.EvaluateNamed(ctx, "rag_rerank", sovereign, sb.String(), qs)
	if err != nil || resp == nil {
		return nil, false
	}
	out := make([]RerankScore, 0, limit)
	for i := 0; i < limit; i++ {
		ans, ok := resp.Answers[fmt.Sprintf("rel_%d", i)]
		if !ok {
			continue
		}
		norm := ans.Score / 3.0
		if norm < 0 {
			norm = 0
		}
		if norm > 1 {
			norm = 1
		}
		out = append(out, RerankScore{
			ID:         candidates[i].ID,
			Score:      norm,
			Confidence: ans.Confidence,
		})
	}
	if len(out) == 0 {
		return nil, false
	}
	return out, true
}

// NeedsGroundingSemantic checks whether a prompt requires workspace-internal
// knowledge retrieval. Fail-open (returns needed=true) on uncertainty, sovereign,
// or error; only skips retrieval when noul < 0.15 AND confidence >= 0.90.
func (c *Client) NeedsGroundingSemantic(ctx context.Context, sovereign bool, prompt, lane string) (needed bool, decided bool) {
	if !c.Enabled() || sovereign || strings.TrimSpace(prompt) == "" {
		return true, false
	}
	input := fmt.Sprintf("LANE: %s\nPROMPT:\n%s", strings.TrimSpace(lane), strings.TrimSpace(prompt))
	qs := map[string]Question{
		"needs_internal_kb": NewNoulQuestion(
			"Does answering or executing this prompt benefit from workspace-specific internal documentation, architecture notes, past decisions, or repository conventions?",
		),
	}
	resp, err := c.EvaluateNamed(ctx, "grounding_gate", sovereign, input, qs)
	if err != nil || resp == nil {
		return true, false
	}
	ans, ok := resp.Answers["needs_internal_kb"]
	if !ok {
		return true, false
	}
	if ans.Noul < 0.15 && ans.Confidence >= 0.90 {
		return false, true
	}
	return true, true
}

// SemanticPair represents a candidate memory/lesson compared against an active one.
type SemanticPair struct {
	CandidateID   string `json:"candidate_id"`
	ExistingID    string `json:"existing_id"`
	CandidateText string `json:"candidate_text"`
	ExistingText  string `json:"existing_text"`
}

// PairVerdict reports whether two memory/lesson entries are semantically
// duplicate or contradictory.
type PairVerdict struct {
	CandidateID string  `json:"candidate_id"`
	ExistingID  string  `json:"existing_id"`
	Duplicate   bool    `json:"duplicate"`
	Contradicts bool    `json:"contradicts"`
	Confidence  float64 `json:"confidence"`
}

// CompareSemanticPairs evaluates up to 100 candidate/existing memory or lesson
// pairs in ONE Gemini Decision 2 call (~170ms) for background curation.
func (c *Client) CompareSemanticPairs(ctx context.Context, sovereign bool, pairs []SemanticPair, minMergeConf float64) ([]PairVerdict, bool) {
	if len(pairs) == 0 || !c.Enabled() || sovereign {
		return nil, false
	}
	if minMergeConf <= 0 || minMergeConf > 1 {
		minMergeConf = 0.92
	}
	limit := len(pairs)
	if limit > 100 {
		limit = 100
	}
	var sb strings.Builder
	sb.WriteString("MEMORY_PAIRS:\n")
	qs := make(map[string]Question, limit*2)
	for i := 0; i < limit; i++ {
		p := pairs[i]
		fmt.Fprintf(&sb, "\n### Pair #%d\nEXISTING (%s): %s\nCANDIDATE (%s): %s\n",
			i, p.ExistingID, strings.TrimSpace(p.ExistingText), p.CandidateID, strings.TrimSpace(p.CandidateText))
		qs[fmt.Sprintf("dup_%d", i)] = NewNoulQuestion(fmt.Sprintf("In Pair #%d, do EXISTING and CANDIDATE state the same rule, fact, or lesson (semantic duplicate)?", i))
		qs[fmt.Sprintf("con_%d", i)] = NewNoulQuestion(fmt.Sprintf("In Pair #%d, does CANDIDATE directly contradict EXISTING?", i))
	}
	resp, err := c.EvaluateNamed(ctx, "memory_curate", sovereign, sb.String(), qs)
	if err != nil || resp == nil {
		return nil, false
	}
	out := make([]PairVerdict, 0, limit)
	for i := 0; i < limit; i++ {
		dup := resp.Answers[fmt.Sprintf("dup_%d", i)]
		con := resp.Answers[fmt.Sprintf("con_%d", i)]
		out = append(out, PairVerdict{
			CandidateID: pairs[i].CandidateID,
			ExistingID:  pairs[i].ExistingID,
			Duplicate:   dup.Noul >= 0.85 && dup.Confidence >= minMergeConf,
			Contradicts: con.Noul >= 0.80 && con.Confidence >= 0.85,
			Confidence:  dup.Confidence,
		})
	}
	return out, true
}

// SelectRelevantItems ranks candidates against taskContext and returns up to
// topK IDs that meet minScore (0..1), sorted highest relevance first.
func (c *Client) SelectRelevantItems(ctx context.Context, sovereign bool, taskContext string, candidates []RerankCandidate, topK int, minScore float64) ([]string, bool) {
	if topK <= 0 {
		topK = 5
	}
	if minScore <= 0 {
		minScore = 0.35
	}
	scores, ok := c.RerankSnippets(ctx, sovereign, taskContext, candidates)
	if !ok {
		return nil, false
	}
	sort.SliceStable(scores, func(i, j int) bool {
		if scores[i].Score != scores[j].Score {
			return scores[i].Score > scores[j].Score
		}
		return scores[i].Confidence > scores[j].Confidence
	})
	var ids []string
	for _, s := range scores {
		if s.Score < minScore {
			continue
		}
		ids = append(ids, s.ID)
		if len(ids) >= topK {
			break
		}
	}
	return ids, true
}
