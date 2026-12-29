package sanitize

import "regexp"

// DF-04: PTY sanitizer stripping dangerous ANSI OSC title/clipboard/escape
// injection sequences before persisting output.log.
var (
	oscSeq = regexp.MustCompile(`\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)`)
	csiSeq = regexp.MustCompile(`\x1b\[[0-9;?]*[ -/]*[@-~]`)
)

// SanitizePTY removes OSC (window title/clipboard/hyperlink) and CSI control
// sequences while preserving printable text and newlines.
func SanitizePTY(input string) string {
	out := oscSeq.ReplaceAllString(input, "")
	out = csiSeq.ReplaceAllString(out, "")
	return out
}
