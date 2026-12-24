package router

import (
	"fmt"
	"unicode/utf8"
)

// F17-Δ6 #52: Tool Output Limits & Surrogate-Safe Paging
// (adapted from Orca `src/shared/tool-output-limits.ts`).
// Truncation markers and paging hints are appended AFTER the capped body so
// they always survive.

const (
	ToolListPageSize     = 20
	ToolOutputMaxChars   = 20_000
	ToolTextPageChars    = 16_000
	ToolDownloadMaxBytes = 2_900_000
)

type TextPage struct {
	Text       string `json:"text"`
	Total      int    `json:"total"`
	NextOffset int    `json:"next_offset,omitempty"`
	HasMore    bool   `json:"has_more"`
}

func sliceRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}

func PageOfText(text string, offset, size int) TextPage {
	if size <= 0 {
		size = ToolTextPageChars
	}
	runes := []rune(text)
	total := len(runes)
	if offset < 0 {
		offset = 0
	}
	if offset > total {
		offset = total
	}
	end := offset + size
	if end > total {
		end = total
	}
	return TextPage{
		Text:       string(runes[offset:end]),
		Total:      total,
		NextOffset: end,
		HasMore:    end < total,
	}
}

func CapToolOutput(text, hint string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = ToolOutputMaxChars
	}
	total := utf8.RuneCountInString(text)
	if total <= maxRunes {
		return text
	}
	clipped := sliceRunes(text, maxRunes)
	return fmt.Sprintf("%s\n[AEGIS: truncated at %d of %d characters. %s]", clipped, maxRunes, total, hint)
}
