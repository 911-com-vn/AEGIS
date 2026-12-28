// Package blueprint compiles an immutable F15 definition snapshot into the
// F16 runtime graph (design §5.1–§5.7), preserving YAML gate order.
package blueprint

import "github.com/aegis/aegis/internal/factory/definition"

// Edge is one ordered transition candidate. Target "end" closes the scope.
type Edge struct {
	Target string `json:"target"`
	When   string `json:"when,omitempty"`
	Index  int    `json:"index"`
	// If is the edge's x-aegis.if; nil leaves the choice to the foreman.
	If *Condition `json:"if,omitempty"`
}

// GateSpec is one stage gate in declaration order.
type GateSpec struct {
	Name                string `json:"name"`
	When                string `json:"when,omitempty"`
	Prompt              string `json:"prompt"`
	Outputs             string `json:"outputs,omitempty"`
	OnApprove           string `json:"on_approve,omitempty"`
	OnChangesRequested  string `json:"on_changes_requested,omitempty"`
}

// StageSpec is one compiled blueprint stage (leaf or inline nested group).
type StageSpec struct {
	Name       string            `json:"name"`
	Worker     string            `json:"worker,omitempty"`
	Prompt     string            `json:"prompt,omitempty"`
	Inputs     []string          `json:"inputs,omitempty"`
	Outputs    []string          `json:"outputs,omitempty"`
	Gates      []GateSpec        `json:"gates,omitempty"`
	To         []Edge            `json:"to,omitempty"`
	Scope      *Compiled         `json:"scope,omitempty"`
	IsGroup    bool              `json:"is_group,omitempty"`
	TaskClass  string            `json:"task_class,omitempty"`
	Complexity string            `json:"complexity,omitempty"`
	ScopePath  []string          `json:"scope_path,omitempty"`
	// MaxEntries is x-aegis.maxEntries; 0 means the service default.
	MaxEntries int `json:"max_entries,omitempty"`
	// Trusted harness verification controls (F16-Δ11 / F17-Δ30 + 6-Mechanism Plan).
	VerifyCommands   []string `json:"verify_commands,omitempty"`
	VerifyTimeoutSec int      `json:"verify_timeout_sec,omitempty"`
	MaxAddedLines    int      `json:"max_added_lines,omitempty"`
	ForbiddenPaths   []string `json:"forbidden_paths,omitempty"`
	ProveRedGreen    bool     `json:"prove_red_green,omitempty"`
	ProveTestCommand string   `json:"prove_test_command,omitempty"`
	ProveTestFiles   []string `json:"prove_test_files,omitempty"`
	RiskSort         bool     `json:"risk_sort,omitempty"`
	RiskShadowMode   *bool    `json:"risk_shadow_mode,omitempty"`
	// ContextMode is x-aegis.contextMode ("full" or "blind_review", F16-Δ12).
	ContextMode string `json:"context_mode,omitempty"`
	// BestOf is x-aegis.bestOf (1..3) for mechanical-winner tournament (F16-Δ15).
	BestOf               int    `json:"best_of,omitempty"`
	BestOfWhenComplexity string `json:"best_of_when_complexity,omitempty"`
}

// Compiled is the runtime view of one blueprint scope.
type Compiled struct {
	Worker    string               `json:"worker"`
	Start     []Edge               `json:"start"`
	Stages    map[string]StageSpec `json:"stages"`
	GateOrder map[string][]string  `json:"gate_order"`
	ScopePath []string             `json:"scope_path,omitempty"`
}

// SnapshotSource is the narrow read surface needed to resolve prompt files.
type SnapshotSource struct {
	Files []definition.File
}

// CompileError marks a definition that cannot be compiled to a runtime graph.
type CompileError struct {
	Code    string
	Message string
}

func (e *CompileError) Error() string { return e.Code + ": " + e.Message }
