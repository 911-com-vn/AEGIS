package spendlimit

import (
	"context"
	"errors"
	"testing"

	"github.com/aegis/aegis/internal/budget"
)

// The run that crosses the ceiling must still be counted, or the principal
// stays below it forever.
func TestRecordCountsPastTheCeiling(t *testing.T) {
	ctx := context.Background()
	store := NewMemoryStore(budget.NewInMemoryTaskBudget())
	if _, err := store.PutPolicy(ctx, Policy{WorkspaceID: "ws", DefaultLimitUSD: 1}, "usr_admin"); err != nil {
		t.Fatal(err)
	}
	c := NewChecker(store, store.Budget)
	for range 2 {
		if err := c.Record(ctx, "ws", "usr_a", 0.75); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Check(ctx, "ws", "usr_a", 0); !errors.Is(err, ErrSpendLimitExceeded) {
		t.Fatalf("Check after 1.50 of 1.00 = %v", err)
	}
}
