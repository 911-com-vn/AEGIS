package redact

import "regexp"

// F17-Δ13 #173: Luhn-verified payment card scrubber so logs/prompts never leak PANs.

var reCardCandidate = regexp.MustCompile(`\b(?:\d[ -]?){13,19}\b`)

func passesLuhn(digits string) bool {
	if len(digits) < 13 || len(digits) > 19 {
		return false
	}
	sum := 0
	alt := false
	for i := len(digits) - 1; i >= 0; i-- {
		n := int(digits[i] - '0')
		if n < 0 || n > 9 {
			return false
		}
		if alt {
			n *= 2
			if n > 9 {
				n -= 9
			}
		}
		sum += n
		alt = !alt
	}
	return sum%10 == 0
}

func ScrubPaymentCards(input string) string {
	return reCardCandidate.ReplaceAllStringFunc(input, func(match string) string {
		var digits []byte
		for i := 0; i < len(match); i++ {
			if match[i] >= '0' && match[i] <= '9' {
				digits = append(digits, match[i])
			}
		}
		if passesLuhn(string(digits)) {
			return "[CARD_REDACTED]"
		}
		return match
	})
}
