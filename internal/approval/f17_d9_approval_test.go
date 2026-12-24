package approval

import (
	"strings"
	"testing"
	"time"
)

func TestSlackCardFallbackAndStatusWebhook(t *testing.T) {
	if err := ValidateSlackCard(51, 10); err == nil {
		t.Fatal("expected block limit error")
	}
	if !strings.Contains(FormatCardPlainFallback("Approve", "Push main", "https://x"), "https://x") {
		t.Fatal("fallback missing url")
	}
	w := BuildStatusWebhook("node.down", "node_agy_01", "offline", "", time.Time{})
	if w.Component != "node_agy_01" || w.Timestamp.IsZero() {
		t.Fatalf("unexpected webhook: %+v", w)
	}
}
