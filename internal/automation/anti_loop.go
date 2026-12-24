package automation

import "strings"

// F17-Δ8 #68: Anti-loop guard prevents bots from re-triggering on their own
// replies or already-processed delivery IDs.

func IsSelfTriggeredEvent(botActorID, eventActorID string, seenDeliveryIDs map[string]bool, deliveryID string) bool {
	if botActorID != "" && strings.EqualFold(strings.TrimSpace(botActorID), strings.TrimSpace(eventActorID)) {
		return true
	}
	if deliveryID != "" && seenDeliveryIDs != nil && seenDeliveryIDs[deliveryID] {
		return true
	}
	return false
}
