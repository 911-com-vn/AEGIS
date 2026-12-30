package decision

import "encoding/json"

const (
	// DefaultModel is Google Gemini Decision 2 (released Dec 15, 2026):
	// 120-170ms latency, $0.10/1M input tokens, zero output tokens, up to 1,000
	// independent typed questions per call over 262,144 shared context tokens.
	DefaultModel = "gemini-decision-2"

	// DefaultGeminiEndpoint is the official Google AI Studio Decisions API beta URL.
	DefaultGeminiEndpoint = "https://generativelanguage.googleapis.com/v1beta/decisions"

	// MaxQuestionsPerRequest is the API batch limit per single prefill call.
	MaxQuestionsPerRequest = 1000
)

// QuestionType identifies one of the three Decisions API question kinds.
type QuestionType string

const (
	QuestionTypeNoul   QuestionType = "noul"
	QuestionTypeChoice QuestionType = "choice"
	QuestionTypeScore  QuestionType = "score"
)

// Question represents a typed Decisions API question (noul, choice, or score).
type Question struct {
	Type         QuestionType `json:"type"`
	Instructions string       `json:"instructions"`
	// Criteria holds map[string]string for choice questions (option ID -> rubric)
	// or []string for score questions (0-based rubric level descriptions).
	Criteria any `json:"criteria,omitempty"`
}

// NewNoulQuestion constructs a binary yes/no probability question.
func NewNoulQuestion(instructions string) Question {
	return Question{
		Type:         QuestionTypeNoul,
		Instructions: instructions,
	}
}

// NewChoiceQuestion constructs a mutually exclusive single-select question (2..255 options).
func NewChoiceQuestion(instructions string, criteria map[string]string) Question {
	return Question{
		Type:         QuestionTypeChoice,
		Instructions: instructions,
		Criteria:     criteria,
	}
}

// NewScoreQuestion constructs an ordered rubric rating question (2..255 levels, 0-indexed).
func NewScoreQuestion(instructions string, levels []string) Question {
	return Question{
		Type:         QuestionTypeScore,
		Instructions: instructions,
		Criteria:     levels,
	}
}

// CreateDecisionRequest matches the official /v1beta/decisions request schema.
type CreateDecisionRequest struct {
	Model     string              `json:"model"`
	Input     any                 `json:"input"`
	Questions map[string]Question `json:"questions"`
}

// Answer captures the polymorphic calibrated answer returned for each question ID.
type Answer struct {
	Type          QuestionType       `json:"type"`
	Noul          float64            `json:"noul,omitempty"`
	Choice        string             `json:"choice,omitempty"`
	Score         float64            `json:"score,omitempty"`
	Probabilities map[string]float64 `json:"probabilities,omitempty"`
	Legend        map[string]string  `json:"legend,omitempty"`
	Confidence    float64            `json:"confidence"`
}

// PromptFeedback reports content-filter blocks from the Decisions API.
type PromptFeedback struct {
	BlockReason string `json:"block_reason,omitempty"`
}

// Usage captures input token statistics (zero output tokens for decision models).
type Usage struct {
	TotalInputTokens int `json:"total_input_tokens,omitempty"`
	InputTokens      int `json:"input_tokens,omitempty"`
	PromptTokenCount int `json:"prompt_token_count,omitempty"`
}

// EffectiveInputTokens returns whichever input token counter the API populated.
func (u Usage) EffectiveInputTokens() int {
	switch {
	case u.TotalInputTokens > 0:
		return u.TotalInputTokens
	case u.InputTokens > 0:
		return u.InputTokens
	default:
		return u.PromptTokenCount
	}
}

// CreateDecisionResponse matches the official /v1beta/decisions response schema.
type CreateDecisionResponse struct {
	Answers        map[string]Answer `json:"answers"`
	PromptFeedback *PromptFeedback   `json:"prompt_feedback,omitempty"`
	Usage          Usage             `json:"usage,omitempty"`

	// Metadata populated locally by Client.Evaluate (not sent by wire API).
	Model           string  `json:"model,omitempty"`
	LatencyMS       int64   `json:"latency_ms,omitempty"`
	EstimatedCostUS float64 `json:"estimated_cost_usd,omitempty"`
}

// RawMetadataJSON marshals a compact, audit-safe subset of decision metadata.
func (r *CreateDecisionResponse) RawMetadataJSON() json.RawMessage {
	if r == nil {
		return nil
	}
	b, _ := json.Marshal(r)
	return b
}
