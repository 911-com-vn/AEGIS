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

func TestBurstController_LocalFirstScaleUpCapAndOrphanReap(t *testing.T) {
	var (
		mu       sync.Mutex
		machines = map[string]flyMachineResponse{}
		seq      = 0
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer test-fly-tok" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/machines"):
			var req struct {
				Name   string `json:"name"`
				Region string `json:"region"`
				Config struct {
					AutoDestroy bool              `json:"auto_destroy"`
					Env         map[string]string `json:"env"`
					Metadata    map[string]string `json:"metadata"`
				} `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			if !req.Config.AutoDestroy {
				t.Errorf("expected auto_destroy=true on Fly machine")
			}
			seq++
			id := "m_" + string(rune('0'+seq))
			m := flyMachineResponse{
				ID:        id,
				Name:      req.Name,
				State:     "started",
				Region:    req.Region,
				CreatedAt: time.Unix(1_800_000_000, 0).UTC().Format(time.RFC3339),
			}
			m.Config.Env = req.Config.Env
			m.Config.Metadata = req.Config.Metadata
			machines[id] = m
			_ = json.NewEncoder(w).Encode(m)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/machines"):
			list := make([]flyMachineResponse, 0, len(machines))
			for _, m := range machines {
				list = append(list, m)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodDelete:
			parts := strings.Split(r.URL.Path, "/")
			delete(machines, parts[len(parts)-1])
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prov := &FlyMachinesProvider{
		AppName: "aegis-burst-app",
		Token:   "test-fly-tok",
		BaseURL: srv.URL,
		Client:  srv.Client(),
	}
	ctrl := NewBurstController(prov, BurstConfig{
		Provider:       "fly",
		Region:         "sin",
		Image:          "registry.fly.io/aegis-worker:latest",
		MaxMachines:    2,
		QueueThreshold: 2,
		OrphanGrace:    5 * time.Minute,
		MaxLifetime:    60 * time.Minute,
		SpawnCooldown:  30 * time.Second,
	})

	ctx := context.Background()
	now := time.Unix(1_800_000_000, 0).UTC()

	// 1. Local VPS has free slots -> MUST NOT spawn cloud burst machine (local-first)
	localWithFree := []NodeStatus{{NodeID: "node_linux_01", Online: true, Active: true, MaxConcurrency: 8, ActiveLoad: 4}}
	if spawned, err := ctrl.Evaluate(ctx, 10, localWithFree, now); err != nil || len(spawned) != 0 {
		t.Fatalf("expected 0 burst spawns when local has free slots, got %d err=%v", len(spawned), err)
	}

	// 2. Local VPS saturated (freeSlots=0) & queueDepth=6 -> spawns 2 machines (capped at MaxMachines=2)
	localFull := []NodeStatus{{NodeID: "node_linux_01", Online: true, Active: true, MaxConcurrency: 8, ActiveLoad: 8}}
	spawned, err := ctrl.Evaluate(ctx, 6, localFull, now)
	if err != nil || len(spawned) != 2 {
		t.Fatalf("expected 2 burst spawns, got %d err=%v", len(spawned), err)
	}

	// 3. ReapOrphans at +6m: machine 1 is online & busy (kept), machine 2 never connected (reaped!)
	nodesAfter := []NodeStatus{
		localFull[0],
		{NodeID: spawned[0].NodeID, Online: true, Active: true, MaxConcurrency: 8, ActiveLoad: 2},
	}
	reaped, err := ctrl.ReapOrphans(ctx, nodesAfter, now.Add(6*time.Minute))
	if err != nil || reaped != 1 {
		t.Fatalf("expected 1 offline orphan reaped, got %d err=%v", reaped, err)
	}
	snap := ctrl.Snapshot(ctx)
	if snap.ActiveCount != 1 || snap.ReapedTotal != 1 || snap.SpawnedTotal != 2 {
		t.Fatalf("unexpected snapshot: %+v", snap)
	}

	// 4. DrainAll destroys remaining machine cleanly
	drained, err := ctrl.DrainAll(ctx)
	if err != nil || drained != 1 {
		t.Fatalf("expected 1 drained, got %d err=%v", drained, err)
	}
}
