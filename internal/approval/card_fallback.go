package approval

import "fmt"

// F17-Δ9 #65: Plain-text fallback when a chat platform rejects rich cards.

func FormatCardPlainFallback(title, summary, actionURL string) string {
	if actionURL != "" {
		return fmt.Sprintf("[%s] %s — %s", title, summary, actionURL)
	}
	return fmt.Sprintf("[%s] %s", title, summary)
}
