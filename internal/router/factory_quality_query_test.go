package router

import (
	"strings"
	"testing"
)

func TestFQScopedQueryAvoidsGenericPlanOrPredicate(t *testing.T) {
	qWithFID, aWithFID := fqScopedQuery(
		"SELECT id FROM factory_pr_cards",
		"ORDER BY created_at DESC LIMIT $3",
		"workspace_id", "factory_id",
		"ws_1", "fac_1", 50,
	)
	if strings.Contains(qWithFID, "OR ") {
		t.Fatalf("expected explicit AND predicate without OR fallback, got: %s", qWithFID)
	}
	if !strings.Contains(qWithFID, "WHERE workspace_id = $1 AND factory_id = $2 ORDER BY created_at DESC LIMIT $3") {
		t.Fatalf("unexpected factory-scoped SQL: %s", qWithFID)
	}
	if len(aWithFID) != 3 || aWithFID[0] != "ws_1" || aWithFID[1] != "fac_1" || aWithFID[2] != 50 {
		t.Fatalf("unexpected factory-scoped args: %#v", aWithFID)
	}

	qAll, aAll := fqScopedQuery(
		"SELECT id FROM factory_pr_cards",
		"ORDER BY created_at DESC LIMIT $3",
		"workspace_id", "factory_id",
		"ws_1", "", 50,
	)
	if strings.Contains(qAll, "factory_id") || strings.Contains(qAll, "OR ") {
		t.Fatalf("expected workspace-only SQL without OR fallback, got: %s", qAll)
	}
	if !strings.Contains(qAll, "WHERE workspace_id = $1 ORDER BY created_at DESC LIMIT $2") {
		t.Fatalf("unexpected workspace-only SQL: %s", qAll)
	}
	if len(aAll) != 2 || aAll[0] != "ws_1" || aAll[1] != 50 {
		t.Fatalf("unexpected workspace-only args: %#v", aAll)
	}
}
