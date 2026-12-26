package knowledge

import "github.com/aegis/aegis/internal/redact"

// Blocked reports whether body holds anything on the arch §19.1 list. The
// write path refuses such a record outright rather than storing part of it.
func Blocked(body string) bool { return redact.Blocked(body) }
