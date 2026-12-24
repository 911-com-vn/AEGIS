package automation

import "strings"

// F17-Δ13 #199: Scope channel conversation history by (workspace, channel, thread)
// so prompts/replies never bleed across rooms or tenants.

func ChannelHistoryScopeKey(workspaceID, channel, threadID string) string {
	return strings.ToLower(strings.TrimSpace(workspaceID)) + ":" +
		strings.ToLower(strings.TrimSpace(channel)) + ":" +
		strings.TrimSpace(threadID)
}
