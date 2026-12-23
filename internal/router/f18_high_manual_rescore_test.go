package router

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/eval"
)

func TestF18HighManualRescoreBinding(t *testing.T) {
	app, _, _, human, _ := f18RouteFixture(t)
	facID := "fac_01ARZ3NDEKTSV4RRFFQ69G5FAV"

	// Missing run_id -> 400.
	status, _ := f18RouteReq(t, app, http.MethodPost, "/api/v1/scorers/quality/results", human,
		map[string]any{"factory_id": facID}, nil)
	if status != http.StatusBadRequest {
		t.Fatalf("missing run_id: got %d, want 400", status)
	}

	// Default fixture has no RunContext -> fail-closed 404.
	status2, _ := f18RouteReq(t, app, http.MethodPost, "/api/v1/scorers/quality/results", human,
		map[string]any{"factory_id": facID, "run_id": "run_other_tenant", "state": "completed"}, nil)
	if status2 != http.StatusNotFound {
		t.Fatalf("unbound run_id: got %d, want 404", status2)
	}
	_ = context.Background
	_ = eval.RunContext{}
	_ = httptest.NewRequest
	_ = strings.NewReader
}
