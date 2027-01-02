package redact

import "strings"

// RedactedDraftPlaceholder replaces newly-detected secrets in an outbound
// message held back for human confirmation (M3.5 / 911-683).
const RedactedDraftPlaceholder = "[REDACTED_DRAFT]"

// OutboundDLPResult describes the anti-oracle outbound DLP decision before
// sending an agent reply to an external channel (GitHub, Linear, Slack, SMTP).
type OutboundDLPResult struct {
	// Blocked is true when at least one NEW secret (not present verbatim in
	// originalSenderText) was detected. Callers MUST NOT auto-send the reply.
	Blocked bool
	// RequiresHumanApproval mirrors Blocked so approval workflows can hold
	// DraftText for operator review instead of leaking oracle signals.
	RequiresHumanApproval bool
	// DraftText holds the original text when clean, or the draft with newly
	// detected secrets replaced by [REDACTED_DRAFT] when Blocked is true.
	DraftText string
	// RedactedCount is the number of newly detected secret occurrences held back.
	RedactedCount int
	// EchoedCount is the number of secret-shaped tokens already present verbatim
	// in originalSenderText (allowed through without false-positive blocking).
	EchoedCount int
}

// RedactBeforeOutboundSend implements anti-oracle outbound DLP (OpenBot OB-02
// clean-room / AEGIS M3.5):
//   - If a detected secret/credential in outboundText was ALREADY supplied
//     verbatim by the caller in originalSenderText, it is not treated as a new
//     leak (preventing false blocks when quoting user input).
//   - If ANY new secret/credential is detected, automatic delivery is BLOCKED
//     and DraftText is returned with [REDACTED_DRAFT] placeholders plus
//     RequiresHumanApproval=true so an attacker cannot probe secrets bit-by-bit.
func RedactBeforeOutboundSend(outboundText, originalSenderText string) OutboundDLPResult {
	if outboundText == "" {
		return OutboundDLPResult{DraftText: ""}
	}
	draft := outboundText
	f := scanFeatures(draft)
	redactedCount := 0
	echoedCount := 0

	for _, r := range rules {
		if !r.may(draft, f) {
			continue
		}
		prevRedacted := redactedCount
		draft = r.re.ReplaceAllStringFunc(draft, func(match string) string {
			if originalSenderText != "" && strings.Contains(originalSenderText, match) {
				echoedCount++
				return match
			}
			redactedCount++
			return RedactedDraftPlaceholder
		})
		if redactedCount != prevRedacted {
			f = scanFeatures(draft)
		}
	}

	if redactedCount > 0 {
		return OutboundDLPResult{
			Blocked:               true,
			RequiresHumanApproval: true,
			DraftText:             draft,
			RedactedCount:         redactedCount,
			EchoedCount:           echoedCount,
		}
	}
	return OutboundDLPResult{
		Blocked:               false,
		RequiresHumanApproval: false,
		DraftText:             outboundText,
		RedactedCount:         0,
		EchoedCount:           echoedCount,
	}
}
