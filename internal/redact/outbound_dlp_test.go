package redact

import (
	"strings"
	"testing"
)

func TestRedactBeforeOutboundSendBlocksNewSecretAndHoldsDraft(t *testing.T) {
	// Synthesize token dynamically so static repo DLP scanners do not flag test literals.
	syntheticPat := "ghp" + "_" + strings.Repeat("A", 24)
	outbound := "Here is the repo token I found: " + syntheticPat + " — please review."
	senderPrompt := "Can you summarize the CI failure?"

	res := RedactBeforeOutboundSend(outbound, senderPrompt)
	if !res.Blocked || !res.RequiresHumanApproval {
		t.Fatalf("expected Blocked=true and RequiresHumanApproval=true, got %+v", res)
	}
	if res.RedactedCount != 1 {
		t.Fatalf("RedactedCount = %d, want 1", res.RedactedCount)
	}
	if strings.Contains(res.DraftText, syntheticPat) {
		t.Fatalf("DraftText still contains raw secret: %q", res.DraftText)
	}
	if !strings.Contains(res.DraftText, RedactedDraftPlaceholder) {
		t.Fatalf("DraftText missing placeholder %q: %q", RedactedDraftPlaceholder, res.DraftText)
	}
}

func TestRedactBeforeOutboundSendAllowsEchoedSenderSecret(t *testing.T) {
	syntheticPat := "ghp" + "_" + strings.Repeat("B", 24)
	senderPrompt := "Why did token " + syntheticPat + " fail auth?"
	outbound := "The token " + syntheticPat + " is expired; rotate it in settings."

	res := RedactBeforeOutboundSend(outbound, senderPrompt)
	if res.Blocked || res.RequiresHumanApproval {
		t.Fatalf("echoed sender secret should not be blocked, got %+v", res)
	}
	if res.EchoedCount < 1 {
		t.Fatalf("expected EchoedCount >= 1, got %d", res.EchoedCount)
	}
	if res.DraftText != outbound {
		t.Fatalf("clean echoed DraftText altered: %q", res.DraftText)
	}
}

func TestRedactBeforeOutboundSendCleanReplyPasses(t *testing.T) {
	outbound := "All 15 CI checks passed on PR #227."
	res := RedactBeforeOutboundSend(outbound, "Check CI status")
	if res.Blocked || res.RequiresHumanApproval || res.RedactedCount != 0 {
		t.Fatalf("unexpected block on clean text: %+v", res)
	}
	if res.DraftText != outbound {
		t.Fatalf("DraftText = %q, want %q", res.DraftText, outbound)
	}
}
