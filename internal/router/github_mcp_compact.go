package router

// F17-Δ9 #54: Compact GitHub PR/issue MCP results before context injection.

func CompactGitHubItem(raw map[string]any) map[string]any {
	keep := []string{"number", "title", "state", "html_url", "head", "base", "labels"}
	out := make(map[string]any, len(keep)+1)
	for _, k := range keep {
		if v, ok := raw[k]; ok {
			out[k] = v
		}
	}
	if body, ok := raw["body"].(string); ok {
		out["body"] = sliceRunes(body, 2000)
	}
	return out
}
