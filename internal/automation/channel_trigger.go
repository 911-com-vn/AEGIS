package automation

import "strings"

// F17-Δ5 #13: Channel-Specific Event Triggers & External Approval Gate.

type ChannelTriggerRule struct {
	Channel        string   `json:"channel"` // slack | gmail | github
	SlackChannels  []string `json:"slack_channels,omitempty"`
	SlackPhrases   []string `json:"slack_phrases,omitempty"`
	SlackReactions []string `json:"slack_reactions,omitempty"`
	AllowedSenders []string `json:"allowed_senders,omitempty"`
	GitHubChecks   []string `json:"github_checks,omitempty"`
	RequireConfirm bool     `json:"require_confirm"`
}

type ChannelEvent struct {
	Channel   string `json:"channel"`
	SubChan   string `json:"sub_chan,omitempty"`
	Text      string `json:"text,omitempty"`
	Reaction  string `json:"reaction,omitempty"`
	Sender    string `json:"sender,omitempty"`
	CheckName string `json:"check_name,omitempty"`
	Action    string `json:"action,omitempty"` // read | reply | send | merge | write
}

func MatchesChannelTrigger(rule ChannelTriggerRule, ev ChannelEvent) bool {
	if !strings.EqualFold(rule.Channel, ev.Channel) {
		return false
	}
	switch strings.ToLower(rule.Channel) {
	case "slack":
		if len(rule.SlackChannels) > 0 && !containsCI(rule.SlackChannels, ev.SubChan) {
			return false
		}
		if len(rule.SlackReactions) > 0 && ev.Reaction != "" && !containsCI(rule.SlackReactions, ev.Reaction) {
			return false
		}
		if len(rule.SlackPhrases) > 0 {
			low := strings.ToLower(ev.Text)
			hit := false
			for _, p := range rule.SlackPhrases {
				if strings.Contains(low, strings.ToLower(p)) {
					hit = true
					break
				}
			}
			if !hit {
				return false
			}
		}
		return true
	case "gmail":
		if len(rule.AllowedSenders) == 0 {
			return false // fail-closed for email triggers without whitelist
		}
		return containsCI(rule.AllowedSenders, ev.Sender)
	case "github":
		if len(rule.GitHubChecks) == 0 {
			return true
		}
		return containsCI(rule.GitHubChecks, ev.CheckName)
	default:
		return false
	}
}

func RequiresExternalApproval(ev ChannelEvent) bool {
	switch strings.ToLower(strings.TrimSpace(ev.Action)) {
	case "reply", "send", "merge", "write", "delete":
		return true
	default:
		return false
	}
}

func containsCI(list []string, target string) bool {
	for _, x := range list {
		if strings.EqualFold(strings.TrimSpace(x), strings.TrimSpace(target)) {
			return true
		}
	}
	return false
}

// EvaluateChannelIntake combines anti-loop suppression (#68), trigger matching
// (Δ5 #13), channel scope isolation (#199), and asker prompt framing (#64).
func EvaluateChannelIntake(workspaceID string, rule ChannelTriggerRule, ev ChannelEvent, botActorID string, seenDeliveryIDs map[string]bool, deliveryID string) (allowed bool, scopeKey, askerPrompt string, needsApproval bool) {
	if IsSelfTriggeredEvent(botActorID, ev.Sender, seenDeliveryIDs, deliveryID) {
		return false, "", "", false
	}
	if !MatchesChannelTrigger(rule, ev) {
		return false, "", "", false
	}
	scopeKey = ChannelHistoryScopeKey(workspaceID, ev.Channel, ev.SubChan)
	needsApproval = rule.RequireConfirm || RequiresExternalApproval(ev)
	askerPrompt = FormatConnectorAskerContext(AskerContext{
		Channel:   ev.Channel,
		Place:     ev.SubChan,
		SenderID:  ev.Sender,
		CanMutate: !needsApproval,
	})
	return true, scopeKey, askerPrompt, needsApproval
}
