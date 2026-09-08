package knowledge

import "regexp"

var (
	reEmail  = regexp.MustCompile(`(?i)\b[^@\s]+@[^@\s]+\.[^@\s]+\b`)
	reCard   = regexp.MustCompile(`\b(?:\d[ -]*?){13,19}\b`)
	reSecret = regexp.MustCompile(`(?i)\b(sk|rk|ghp|xai)[-_][A-Za-z0-9]{16,}\b`)
)

func Blocked(body string) bool {
	return reEmail.MatchString(body) || reCard.MatchString(body) || reSecret.MatchString(body)
}
