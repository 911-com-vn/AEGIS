package knowledge

import "strings"

func JoinGrounding(snippets []Snippet) string {
	if len(snippets) == 0 {
		return ""
	}
	parts := make([]string, len(snippets))
	for i, s := range snippets {
		parts[i] = s.Text
	}
	return strings.Join(parts, "\n---\n")
}
