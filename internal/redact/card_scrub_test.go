package redact

import (
	"strings"
	"testing"
)

func TestScrubPaymentCards(t *testing.T) {
	// Standard Stripe/Luhn test card number.
	out := ScrubPaymentCards("card=4242 4242 4242 4242 ok")
	if strings.Contains(out, "4242") {
		t.Fatalf("PAN leaked: %q", out)
	}
	if got := ScrubPaymentCards("id=123456789012345"); !strings.Contains(got, "123456789012345") {
		t.Fatalf("non-Luhn numeric ID must stay intact, got %q", got)
	}
}
