package workitem

import (
	"fmt"
	"strings"

	"github.com/aegis/aegis/internal/decision"
)

const (
	MinToolCallBudget          = 15
	HardCeilingReadonlyToolCap = 120
	HardCeilingWriteToolCap    = 250
)

// ToolBudgetInput carries the hierarchical inputs for resolving a run's tool-call cap.
type ToolBudgetInput struct {
	Profile              string // "readonly" | "coding" | ...
	Stage                string // "security_scan" | "review" | "fix" | ...
	Scope                string // "small" | "medium" | "large"
	ExplicitMaxToolCalls int    // optional work-item / CLI override (>0)
}

// ToolBudgetResult is the clamped per-run budget passed to node-daemon and prompted to the agent.
type ToolBudgetResult struct {
	MaxToolCalls  int
	SoftToolCalls int
	HardCeiling   int
	Scope         string
	Source        string // "explicit" | "scope_tier"
}

// ResolveToolCallBudget resolves a safe, clamped tool-call budget following:
// 1) Explicit Work Item / CLI override (clamped to [15, hard_ceiling])
// 2) Stage/Profile/Scope matrix (small / medium / large)
func ResolveToolCallBudget(in ToolBudgetInput) ToolBudgetResult {
	prof := strings.ToLower(strings.TrimSpace(in.Profile))
	stg := strings.ToLower(strings.TrimSpace(in.Stage))
	scope := strings.ToLower(strings.TrimSpace(in.Scope))
	if scope != decision.TaskScopeSmall && scope != decision.TaskScopeMedium && scope != decision.TaskScopeLarge {
		scope = decision.TaskScopeMedium
	}

	isReadonly := prof == "readonly"
	ceiling := HardCeilingWriteToolCap
	if isReadonly {
		ceiling = HardCeilingReadonlyToolCap
	}

	var maxCalls int
	source := "scope_tier"
	if in.ExplicitMaxToolCalls > 0 {
		maxCalls = in.ExplicitMaxToolCalls
		source = "explicit"
	} else if isReadonly && stg == "security_scan" {
		switch scope {
		case decision.TaskScopeSmall:
			maxCalls = 35
		case decision.TaskScopeLarge:
			maxCalls = 90
		default:
			maxCalls = 60
		}
	} else if isReadonly {
		switch scope {
		case decision.TaskScopeSmall:
			maxCalls = 30
		case decision.TaskScopeLarge:
			maxCalls = 75
		default:
			maxCalls = 50
		}
	} else {
		switch scope {
		case decision.TaskScopeSmall:
			maxCalls = 80
		case decision.TaskScopeLarge:
			maxCalls = 200
		default:
			maxCalls = 150
		}
	}

	if maxCalls < MinToolCallBudget {
		maxCalls = MinToolCallBudget
	}
	if maxCalls > ceiling {
		maxCalls = ceiling
	}
	soft := int(float64(maxCalls) * 0.85)
	if soft < 10 {
		soft = 10
	}
	if soft >= maxCalls {
		soft = maxCalls - 1
	}
	return ToolBudgetResult{
		MaxToolCalls:  maxCalls,
		SoftToolCalls: soft,
		HardCeiling:   ceiling,
		Scope:         scope,
		Source:        source,
	}
}

func extractExplicitMaxToolCalls(wi WorkItem) int {
	if wi.SourceRef == nil {
		return 0
	}
	switch v := wi.SourceRef["max_tool_calls"].(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	}
	return 0
}

func formatToolBudgetPromptNote(b ToolBudgetResult) string {
	return fmt.Sprintf(
		"\n## Dynamic Tool-Call Budget\n- Scope tier: `%s` | Tool-call budget: `%d` calls (soft wind-down at `%d`).\n- Pace reconnaissance and emit your final ```aegis-output JSON block before reaching %d tool calls.\n",
		b.Scope, b.MaxToolCalls, b.SoftToolCalls, b.SoftToolCalls,
	)
}
