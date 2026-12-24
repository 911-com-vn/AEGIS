package cluster

import "time"

// F17-Δ20 #288: Write attribution record.
type WriteAttribution struct {
	PrincipalID string
	ClientID    string
	Action      string
	At          time.Time
}

// F17-Δ20 #295: Track file ownership per workflow so deletion cleans artifacts.
func FilterOwnedFiles(ownerID string, records map[string]string) []string {
	var out []string
	for file, owner := range records {
		if owner == ownerID {
			out = append(out, file)
		}
	}
	return out
}

// F17-Δ20 #296: Reply watch evidence check.
func IsReplyWatchDue(askedAt, now time.Time, waitDuration time.Duration) bool {
	if waitDuration <= 0 {
		waitDuration = 24 * time.Hour
	}
	return now.Sub(askedAt) >= waitDuration
}

// F17-Δ20 #298: Lineage cycle & window claim conflict detector.
func HasLineageCycle(parent map[string]string, node string) bool {
	seen := map[string]bool{}
	cur := node
	for cur != "" {
		if seen[cur] {
			return true
		}
		seen[cur] = true
		cur = parent[cur]
	}
	return false
}
