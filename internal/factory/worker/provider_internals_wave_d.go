package worker

import "strings"

// F17-Δ14 #191, #192, #195, #196: Provider internals helpers.

// #191: Context token breakdown across prompt categories.
type ContextCategories struct {
	System   int `json:"system"`
	Tools    int `json:"tools"`
	MCP      int `json:"mcp"`
	Memory   int `json:"memory"`
	Messages int `json:"messages"`
}

func (c ContextCategories) Total() int {
	return c.System + c.Tools + c.MCP + c.Memory + c.Messages
}

// #192: Detect skills lost after an upgrade/sync.
func DetectLostSkills(before, after []string) []string {
	present := map[string]bool{}
	for _, s := range after {
		present[strings.ToLower(strings.TrimSpace(s))] = true
	}
	var lost []string
	for _, s := range before {
		if !present[strings.ToLower(strings.TrimSpace(s))] {
			lost = append(lost, s)
		}
	}
	return lost
}

// #195: Distinguish Codex sandbox denials from syntax/model failures.
func IsCodexSandboxDenial(stderr string) bool {
	low := strings.ToLower(stderr)
	return strings.Contains(low, "sandbox denied") ||
		strings.Contains(low, "operation not permitted") ||
		strings.Contains(low, "read-only file system")
}

// #196: Background wait descriptor surfaced to AttentionQueue.
type BackgroundWait struct {
	RunID   string `json:"run_id"`
	Command string `json:"command"`
	Reason  string `json:"reason"`
}
