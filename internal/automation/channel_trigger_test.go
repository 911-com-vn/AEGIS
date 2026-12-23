package automation

import "testing"

func TestMatchesChannelTriggerAndApprovalGate(t *testing.T) {
	slackRule := ChannelTriggerRule{
		Channel:       "slack",
		SlackChannels: []string{"#eng"},
		SlackPhrases:  []string{"@aegis"},
	}
	if !MatchesChannelTrigger(slackRule, ChannelEvent{Channel: "slack", SubChan: "#eng", Text: "hey @aegis fix ci"}) {
		t.Fatal("expected slack trigger match")
	}
	if MatchesChannelTrigger(slackRule, ChannelEvent{Channel: "slack", SubChan: "#random", Text: "hey @aegis"}) {
		t.Fatal("wrong channel must not match")
	}

	// Gmail fails closed without allowed senders.
	if MatchesChannelTrigger(ChannelTriggerRule{Channel: "gmail"}, ChannelEvent{Channel: "gmail", Sender: "a@b.com"}) {
		t.Fatal("gmail without whitelist must fail closed")
	}
	if !MatchesChannelTrigger(ChannelTriggerRule{Channel: "gmail", AllowedSenders: []string{"vip@co.com"}}, ChannelEvent{Channel: "gmail", Sender: "VIP@co.com"}) {
		t.Fatal("expected gmail whitelist match")
	}

	if !RequiresExternalApproval(ChannelEvent{Action: "reply"}) {
		t.Fatal("external reply must require approval")
	}
	if RequiresExternalApproval(ChannelEvent{Action: "read"}) {
		t.Fatal("read should not require approval")
	}
}
