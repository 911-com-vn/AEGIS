package knowledge

import "testing"

func TestNeedsGrounding(t *testing.T) {
	long := "Please analyze the customer churn data and produce a report with recommendations"
	short := "hi"
	cases := []struct {
		name           string
		prompt         string
		lane           string
		wsHasKnowledge bool
		want           bool
	}{
		{"empty KB", long, "slow", false, false},
		{"short prompt", short, "slow", true, false},
		{"normal prompt with KB", long, "slow", true, true},
		{"code lane with KB", long, "code", true, true},
		{"short code lane", short, "code", true, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := NeedsGrounding(tc.prompt, tc.lane, tc.wsHasKnowledge)
			if got != tc.want {
				t.Fatalf("NeedsGrounding(%q, %q, %v) = %v, want %v",
					tc.prompt, tc.lane, tc.wsHasKnowledge, got, tc.want)
			}
		})
	}
}
