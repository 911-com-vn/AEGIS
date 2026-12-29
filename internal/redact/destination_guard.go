package redact

import (
	"errors"
	"net/url"
	"strings"
)

// ErrDestinationChangeRequiresCredential is returned when an update modifies
// a secret-bearing endpoint, host, or URL without supplying a new credential.
// (Dify DF-14: prevents low-privilege admins from redirecting stored keys.)
var ErrDestinationChangeRequiresCredential = errors.New("destination_change_requires_credential")

// NormalizeDestination canonicalizes an endpoint/URL or host string so trivial
// casing or trailing-slash differences do not trigger false positives, while
// any scheme, host, port, or path change is caught.
func NormalizeDestination(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if u, err := url.Parse(s); err == nil && u.Scheme != "" && u.Host != "" {
		u.Scheme = strings.ToLower(u.Scheme)
		u.Host = strings.ToLower(u.Host)
		u.Path = strings.TrimRight(u.Path, "/")
		return u.String()
	}
	return strings.ToLower(strings.TrimRight(s, "/"))
}

// RequireCredentialOnDestinationChange enforces that changing any destination
// field (e.g. url, base_url, host, command, args) on an integration that holds
// stored credentials requires supplying fresh credential material.
func RequireCredentialOnDestinationChange(oldDest, newDest map[string]string, hasNewCredential bool) error {
	if hasNewCredential {
		return nil
	}
	for k, oldVal := range oldDest {
		normOld := NormalizeDestination(oldVal)
		normNew := NormalizeDestination(newDest[k])
		if normOld != normNew {
			return ErrDestinationChangeRequiresCredential
		}
	}
	for k, newVal := range newDest {
		if _, existed := oldDest[k]; !existed && NormalizeDestination(newVal) != "" {
			return ErrDestinationChangeRequiresCredential
		}
	}
	return nil
}

// HasFreshSecretValue reports whether a map contains at least one non-empty
// value distinct from the provided masked sentinel (e.g. MaskedMCPSecret).
func HasFreshSecretValue(vals map[string]string, maskedSentinel string) bool {
	for _, v := range vals {
		t := strings.TrimSpace(v)
		if t != "" && t != maskedSentinel {
			return true
		}
	}
	return false
}
