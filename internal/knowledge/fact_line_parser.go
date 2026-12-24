package knowledge

import "strings"

// F17-Δ8 #72: Memory fact-line parser preserving Markdown code fences & anchors
// (adapted from Orca `bot-memory-fact-line.ts` & `bot-memory-fences.ts`).

type MemoryFactLine struct {
	Anchor string `json:"anchor,omitempty"`
	Text   string `json:"text"`
}

func ParseMemoryFactLines(markdown string) []MemoryFactLine {
	var facts []MemoryFactLine
	inFence := false
	for _, raw := range strings.Split(markdown, "\n") {
		line := strings.TrimSpace(raw)
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			inFence = !inFence
			continue
		}
		if inFence || !strings.HasPrefix(line, "- ") {
			continue
		}
		body := strings.TrimSpace(strings.TrimPrefix(line, "- "))
		if body == "" {
			continue
		}
		var anchor string
		if idx := strings.Index(body, "<!--"); idx >= 0 {
			if end := strings.Index(body[idx:], "-->"); end > 0 {
				anchor = strings.TrimSpace(body[idx+4 : idx+end])
				body = strings.TrimSpace(body[:idx])
			}
		}
		facts = append(facts, MemoryFactLine{Anchor: anchor, Text: body})
	}
	return facts
}
