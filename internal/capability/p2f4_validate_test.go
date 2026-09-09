package capability_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/capability"
)

// P2-F4: malformed claims must be rejected by Claims.Validate.
// These are the exact checks the F4 mint path now relies on (Issue
// calls Validate before signing).
func TestValidateRejectsBadClaims(t *testing.T) {
	cases := []struct {
		name   string
		modify func(c *capability.Claims)
		want   string
	}{
		{"bad subject", func(c *capability.Claims) { c.Subject = "root" }, "invalid subject"},
		{"bad workspace", func(c *capability.Claims) { c.Workspace = "default" }, "invalid workspace"},
		{"bad risk class", func(c *capability.Claims) { c.RiskClass = "ultra" }, "invalid risk class"},
		{"depth exceeds max", func(c *capability.Claims) { c.Depth = 5; c.MaxDepth = 2 }, "depth must be in"},
		{"negative max_depth", func(c *capability.Claims) { c.MaxDepth = -1 }, "max_depth"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := &capability.Claims{
				Subject:   "usr_alice",
				Workspace: "ws_test",
				RiskClass: capability.RiskRead,
				IssuedAt:  time.Now(),
				ExpiresAt: time.Now().Add(1 * time.Hour),
				MaxDepth:  3,
				Depth:     0,
			}
			tc.modify(c)
			err := c.Validate()
			if err == nil {
				t.Fatalf("%s: expected error, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("%s: got %q, want substring %q", tc.name, err.Error(), tc.want)
			}
		})
	}
}

// Verify the P2-F4 test fixture itself is sane: keeping the
// reference case in one place helps when Validate is extended.
func TestValidateAcceptsGoodClaims(t *testing.T) {
	good := &capability.Claims{
		Subject:   "usr_alice",
		Workspace: "ws_test",
		RiskClass: capability.RiskRead,
		IssuedAt:  time.Now(),
		ExpiresAt: time.Now().Add(1 * time.Hour),
		MaxDepth:  3,
		Depth:     0,
	}
	if err := good.Validate(); err != nil {
		t.Fatalf("good claims rejected: %v", err)
	}
}

// _ keeps the context import in case future cases need it.
var _ = context.Background
