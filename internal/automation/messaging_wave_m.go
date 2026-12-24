package automation

import (
	"regexp"
	"strings"
)

// F17-Δ23 #382: Chunk long outbound messages without splitting fenced code blocks.
func ChunkMessageSafe(text string, maxChars int) []string {
	if maxChars <= 0 {
		maxChars = 1900
	}
	if len(text) <= maxChars {
		return []string{text}
	}
	var chunks []string
	var cur strings.Builder
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
		}
		if cur.Len()+len(line)+1 > maxChars && cur.Len() > 0 {
			if inFence {
				cur.WriteString("```\n")
			}
			chunks = append(chunks, strings.TrimRight(cur.String(), "\n"))
			cur.Reset()
			if inFence {
				cur.WriteString("```\n")
			}
		}
		cur.WriteString(line)
		cur.WriteByte('\n')
	}
	if cur.Len() > 0 {
		chunks = append(chunks, strings.TrimRight(cur.String(), "\n"))
	}
	return chunks
}

var mentionRe = regexp.MustCompile(`@([A-Za-z0-9_-]+)`)

// F17-Δ23 #383: Parse @mentions outside fenced code blocks.
func ExtractMentionsOutsideCode(text string) []string {
	var out []string
	seen := map[string]bool{}
	inFence := false
	for _, line := range strings.Split(text, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "```") {
			inFence = !inFence
			continue
		}
		if inFence {
			continue
		}
		for _, m := range mentionRe.FindAllStringSubmatch(line, -1) {
			name := strings.ToLower(m[1])
			if !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	return out
}

// F17-Δ23 #384: In-place status post coalescing key.
func StatusPostKey(workspaceID, runID string) string {
	return workspaceID + ":status:" + runID
}
