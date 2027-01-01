package cluster

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestDaytonaProvider_SpawnListFilterAndDestroy(t *testing.T) {
	var (
		mu        sync.Mutex
		sandboxes = map[string]daytonaSandboxResponse{
			// Foreign non-AEGIS sandbox must never be returned by List
			"sbx_foreign": {
				ID:     "sbx_foreign",
				Name:   "dev-box",
				State:  "started",
				Target: "byoc-k8s",
				Labels: map[string]string{"owner": "other"},
			},
		}
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer daytona-key" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/sandbox":
			var req struct {
				Name   string            `json:"name"`
				Target string            `json:"target"`
				Labels map[string]string `json:"labels"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			sbx := daytonaSandboxResponse{
				ID:        "sbx_aegis_1",
				Name:      req.Name,
				State:     "started",
				Target:    req.Target,
				Labels:    req.Labels,
				CreatedAt: time.Unix(1_800_000_000, 0).UTC().Format(time.RFC3339),
			}
			sandboxes[sbx.ID] = sbx
			_ = json.NewEncoder(w).Encode(sbx)
		case r.Method == http.MethodGet && r.URL.Path == "/sandbox":
			list := make([]daytonaSandboxResponse, 0, len(sandboxes))
			for _, s := range sandboxes {
				list = append(list, s)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/sandbox/"):
			id := strings.TrimPrefix(r.URL.Path, "/sandbox/")
			delete(sandboxes, id)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prov := &DaytonaProvider{
		APIKey:  "daytona-key",
		BaseURL: srv.URL,
		Target:  "byoc-k8s",
		Client:  srv.Client(),
	}
	ctx := context.Background()
	inst, err := prov.Spawn(ctx, BurstSpec{
		NodeID:   "node_burst_daytona_1",
		Name:     "aegis-burst-1",
		CPUs:     4,
		MemoryMB: 8192,
		Image:    "registry.internal/aegis-worker:latest",
		Env:      map[string]string{"AEGIS_BURST_IDLE_EXIT_MS": "180000"},
	})
	if err != nil || inst.ID != "sbx_aegis_1" || inst.Provider != "daytona" {
		t.Fatalf("unexpected spawn result: %+v err=%v", inst, err)
	}

	list, err := prov.List(ctx)
	if err != nil || len(list) != 1 || list[0].ID != "sbx_aegis_1" {
		t.Fatalf("expected only aegis_managed sandbox in List, got %+v err=%v", list, err)
	}

	if err := prov.Destroy(ctx, inst.ID); err != nil {
		t.Fatalf("destroy failed: %v", err)
	}
	list2, err := prov.List(ctx)
	if err != nil || len(list2) != 0 {
		t.Fatalf("expected 0 managed sandboxes after destroy, got %+v err=%v", list2, err)
	}
}
