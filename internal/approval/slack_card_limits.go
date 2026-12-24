package approval

import "fmt"

// F17-Δ9 #63: Slack card schema & size limits validator.

const (
	MaxSlackBlocks     = 50
	MaxSlackTextChars  = 3000
)

func ValidateSlackCard(blocks int, textChars int) error {
	if blocks > MaxSlackBlocks {
		return fmt.Errorf("slack card exceeds %d blocks (%d)", MaxSlackBlocks, blocks)
	}
	if textChars > MaxSlackTextChars {
		return fmt.Errorf("slack card text exceeds %d chars (%d)", MaxSlackTextChars, textChars)
	}
	return nil
}
