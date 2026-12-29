package worker

import "github.com/aegis/aegis/internal/factory/definition"

// ConfigLayer holds declared x-aegis values at one inheritance level.
type ConfigLayer struct {
	Engine          string
	Model           string
	Profile         string
	Isolation       string
	EgressBroker    *bool
	ReasoningLevel  string
	RunnerLabels    []string
	TaskClass       string
	Complexity      string
	BudgetMaxUsd    float64
	HasBudgetMaxUsd bool
}

// ResolvedWorker is one worker's effective config + instructions.
type ResolvedWorker struct {
	Effective    EffectiveConfig
	Instructions string
	SourceSHA256 string
}

// RouterRule is one deterministic first-match rule in routers/<slug>.yaml.
type RouterRule struct {
	When           map[string]any `yaml:"when" json:"when"`
	Engine         string         `yaml:"engine" json:"engine"`
	Model          string         `yaml:"model" json:"model"`
	ReasoningLevel string         `yaml:"reasoningLevel" json:"reasoningLevel"`
	Tier           string         `yaml:"tier" json:"tier"` // "local" | "cloud" (W15)
}

// RouterSpec is one routers/<slug>.yaml file.
type RouterSpec struct {
	Slug           string           `json:"slug"`
	Name           string           `json:"name,omitempty"`
	Type           string           `json:"type"` // "prompt" | "complexity"
	Default        string           `json:"default"`
	Engine         string           `json:"engine,omitempty"`
	ReasoningLevel string           `json:"reasoning_level,omitempty"`
	Routing        []map[string]any `json:"routing,omitempty"`
	Rules          []RouterRule     `json:"rules,omitempty"`
}

// RouterInput is the deterministic resolution input (§7 step 1).
type RouterInput struct {
	RouterSlug     string
	Stage          string
	TaskClass      string
	Complexity     string
	WorkerRole     string
	RequestedModel string
	BaseEngine     string
	BaseModel      string
	Sovereign      bool
	// Tiers is the W16 AEGIS_MODEL_TIERS registry; nil falls back to env.
	Tiers *ModelTierRegistry
}

// ExecutionBudget carries runtime boundaries injected into the worker prompt (F17-Δ31).
type ExecutionBudget struct {
	StageTimeoutMinutes int
	MaxAddedLines       int
	ForbiddenPaths      []string
	Attempt             int
	MaxEntries          int
	HasHarnessVerify    bool
}

// ComposeInput carries the 5 prompt blocks (§5).
type ComposeInput struct {
	Instructions string
	StagePrompt  string
	Playbooks    string           // guidance written by people; "" without any
	Rules        []string         // standing rules after the stage prompt, never truncated
	Budget       *ExecutionBudget // optional; nil keeps legacy output byte-identical
	Catalog      []Skill          // all visible skills for block [3]
	Skills       []Skill          // activated skills (bodies) for block [4]
	Grounding    string
	MaxTokens    int // <=0 => 12000
}

// Contract implemented by internal/factory/worker/config.go, skills.go,
// router.go and prompt.go (lane T2–T5).
func LoadConfigLayers(snap definition.Snapshot) (factoryLayer ConfigLayer, defaults ConfigLayer, workers map[string]ResolvedWorker, err error) {
	return loadConfigLayers(snap)
}

func ResolveRouter(snap definition.Snapshot, in RouterInput) (*RouterDecision, error) {
	return resolveRouter(snap, in)
}

func DiscoverSkills(snap definition.Snapshot, workerName, stageText, title, body string) (visible, activated []Skill, err error) {
	return discoverSkills(snap, workerName, stageText, title, body)
}

func ComposePrompt(in ComposeInput) (prompt string, tokensEst int, err error) {
	return composePrompt(in)
}

// EngineMatrixParity is exercised by unit tests reading engine_matrix.mjs (R6).
func ValidEngine(engine string) bool {
	switch engine {
	case EngineClaude, EngineCodex, EngineAgy, EngineQoderCLI, EngineDeepSeek, EngineACP, EngineMock:
		return true
	default:
		return false
	}
}
