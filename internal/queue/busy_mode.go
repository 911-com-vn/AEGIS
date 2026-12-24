package queue

import "strings"

// F17-Δ6 #21: Explicit busy-message delivery preference when a user sends a
// new prompt while an agent run is already busy (adapted from OpenBot
// `busy-message-mode-preference-store.ts`).
type BusyMessageMode string

const (
	BusyModeQueue     BusyMessageMode = "queue"
	BusyModeSteer     BusyMessageMode = "steer"
	BusyModeInterrupt BusyMessageMode = "interrupt"
)

func ParseBusyMessageMode(raw string) BusyMessageMode {
	switch BusyMessageMode(strings.ToLower(strings.TrimSpace(raw))) {
	case BusyModeSteer:
		return BusyModeSteer
	case BusyModeInterrupt:
		return BusyModeInterrupt
	default:
		return BusyModeQueue
	}
}

func (m BusyMessageMode) Valid() bool {
	return m == BusyModeQueue || m == BusyModeSteer || m == BusyModeInterrupt
}
