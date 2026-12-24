package cluster

import "strings"

// F17-Δ24 Wave N Arch P2/P3 helpers:
// #310 saved card projection, #320 stale ownership cleanup, #329 endpoint choice,
// #339 ripgrep cancel key, #348 power team policy, #356 updater log entry,
// #370 connector adapter descriptor, #386 email preset lookup, #387 draft-send split,
// #388 email error class, #389 CRM change event, #392 browser extension link,
// #393 obsidian bridge descriptor, #397 structured chat naming.

func PruneDeletedRefs(refs, existing map[string]bool) []string {
	var removed []string
	for id := range refs {
		if !existing[id] {
			delete(refs, id)
			removed = append(removed, id)
		}
	}
	return removed
}

func ChooseServeEndpoint(localHealthy bool, localURL, remoteURL string) string {
	if localHealthy && strings.TrimSpace(localURL) != "" {
		return localURL
	}
	return remoteURL
}

func SuggestStructuredTitle(firstPrompt string, maxRunes int) string {
	if maxRunes <= 0 {
		maxRunes = 48
	}
	clean := strings.Join(strings.Fields(firstPrompt), " ")
	runes := []rune(clean)
	if len(runes) <= maxRunes {
		return clean
	}
	return string(runes[:maxRunes-1]) + "…"
}

func ClassifyEmailError(raw string) string {
	s := strings.ToLower(raw)
	switch {
	case strings.Contains(s, "auth") || strings.Contains(s, "535"):
		return "auth_failed"
	case strings.Contains(s, "quota") || strings.Contains(s, "552"):
		return "quota_exceeded"
	case strings.Contains(s, "tls") || strings.Contains(s, "cert"):
		return "tls_error"
	default:
		return "unknown"
	}
}
