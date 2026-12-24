package identity

import (
	"fmt"
	"sort"
	"strings"
)

// F17-Δ7 #15: Refuse switching the host account while connectors/bots remain
// bound to a different owner (adapted from Orca `bot-account-switch-blocker.ts`).

type BoundConnector struct {
	BotName string
	OwnerID string
}

func CheckAccountSwitchBlocked(bound []BoundConnector, nextUserID string) (blocked bool, reason string) {
	seen := map[string]struct{}{}
	var names []string
	for _, b := range bound {
		if b.OwnerID == "" || b.OwnerID == nextUserID {
			continue
		}
		if _, dup := seen[b.BotName]; dup {
			continue
		}
		seen[b.BotName] = struct{}{}
		names = append(names, b.BotName)
	}
	if len(names) == 0 {
		return false, ""
	}
	sort.Strings(names)
	return true, fmt.Sprintf("remove or transfer connectors owned by another account first: %s", strings.Join(names, ", "))
}
