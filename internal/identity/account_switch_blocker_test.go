package identity

import "testing"

func TestCheckAccountSwitchBlocked(t *testing.T) {
	blocked, reason := CheckAccountSwitchBlocked([]BoundConnector{{BotName: "ops-bot", OwnerID: "u1"}}, "u2")
	if !blocked || reason == "" {
		t.Fatalf("expected blocked, got %v %q", blocked, reason)
	}
	if b, _ := CheckAccountSwitchBlocked([]BoundConnector{{BotName: "ops-bot", OwnerID: "u1"}}, "u1"); b {
		t.Fatal("same owner must not be blocked")
	}
}
