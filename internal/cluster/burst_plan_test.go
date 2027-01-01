package cluster

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestComputeBurstOpPlan_Tiers(t *testing.T) {
	cases := []struct {
		count       int
		wantTier    string
		wantWorkers int
		wantBatch   int
	}{
		{0, "none", 0, 0},
		{1, "single", 1, 1},
		{5, "small", 5, 5},
		{10, "small", 8, 10},
		{50, "medium", 16, 25},
		{100, "medium", 16, 25},
		{500, "large", 24, 50},
		{1000, "large", 24, 50},
	}
	for _, tc := range cases {
		p := ComputeBurstOpPlan(tc.count)
		if p.Tier != tc.wantTier || p.Workers != tc.wantWorkers || p.BatchSize != tc.wantBatch {
			t.Errorf("count=%d: got tier=%s workers=%d batch=%d; want tier=%s workers=%d batch=%d",
				tc.count, p.Tier, p.Workers, p.BatchSize, tc.wantTier, tc.wantWorkers, tc.wantBatch)
		}
		if p.Workers > 24 {
			t.Errorf("count=%d: workers=%d exceeded hard safety cap 24", tc.count, p.Workers)
		}
	}
}

func TestComputeScaleUpWave_ProgressiveScaling(t *testing.T) {
	// Small burst: queue=6, 4 slots/machine -> need=2 -> wave=2
	if got := ComputeScaleUpWave(6, 4, 0, 10); got != 2 {
		t.Fatalf("small burst: got %d, want 2", got)
	}
	// Medium burst: queue=40, 2 slots/machine -> need=20 -> wave=10
	if got := ComputeScaleUpWave(40, 2, 0, 100); got != 10 {
		t.Fatalf("medium burst: got %d, want 10", got)
	}
	// 100-machine burst: queue=400, 4 slots/machine -> need=100 -> wave=25
	if got := ComputeScaleUpWave(400, 4, 0, 100); got != 25 {
		t.Fatalf("100-machine burst: got %d, want 25", got)
	}
	// 1000-machine burst: queue=4000, 4 slots/machine -> need=1000 -> wave=50
	if got := ComputeScaleUpWave(4000, 4, 0, 1000); got != 50 {
		t.Fatalf("1000-machine burst: got %d, want 50", got)
	}
	// Respects remaining room
	if got := ComputeScaleUpWave(4000, 4, 995, 1000); got != 5 {
		t.Fatalf("room cap: got %d, want 5", got)
	}
}

func TestRunBurstPool_Scale1000BoundedConcurrency(t *testing.T) {
	const total = 1000
	items := make([]int, total)
	for i := range items {
		items[i] = i
	}
	plan := ComputeBurstOpPlan(total)
	plan.PaceInterval = 0 // disable wall-clock sleep in unit test

	var inFlight atomic.Int64
	var peak atomic.Int64

	results := RunBurstPool(context.Background(), items, plan, func(_ context.Context, v int) (int, error) {
		cur := inFlight.Add(1)
		for {
			old := peak.Load()
			if cur <= old || peak.CompareAndSwap(old, cur) {
				break
			}
		}
		time.Sleep(100 * time.Microsecond)
		inFlight.Add(-1)
		return v * 2, nil
	})

	if len(results) != total {
		t.Fatalf("got %d results, want %d", len(results), total)
	}
	for i, r := range results {
		if r.Err != nil || r.Value != i*2 {
			t.Fatalf("item %d: got val=%d err=%v", i, r.Value, r.Err)
		}
	}
	if peak.Load() > int64(plan.Workers) {
		t.Fatalf("peak concurrency %d exceeded plan.Workers=%d", peak.Load(), plan.Workers)
	}
	if peak.Load() < 2 {
		t.Fatalf("expected parallel execution, got peak=%d", peak.Load())
	}
}

func TestRunBurstPool_AIMDRateLimitRetry(t *testing.T) {
	items := make([]int, 20)
	for i := range items {
		items[i] = i
	}
	plan := BurstOpPlan{
		Count:      20,
		Tier:       "medium",
		Workers:    8,
		BatchSize:  20,
		MaxRetries: 3,
	}

	var attempts [20]atomic.Int32
	results := RunBurstPool(context.Background(), items, plan, func(_ context.Context, id int) (int, error) {
		n := attempts[id].Add(1)
		if id%4 == 0 && n == 1 {
			return 0, &BurstRateLimitError{
				StatusCode: http.StatusTooManyRequests,
				RetryAfter: 5 * time.Millisecond,
				Msg:        "rate limited",
			}
		}
		return id, nil
	})

	for i, r := range results {
		if r.Err != nil {
			t.Fatalf("item %d failed after retry: %v", i, r.Err)
		}
		if i%4 == 0 && r.Attempts < 2 {
			t.Fatalf("item %d expected >=2 attempts, got %d", i, r.Attempts)
		}
	}
}

func TestFlyMachinesProvider_ParallelDrainWith412And429(t *testing.T) {
	const numMachines = 12
	var (
		mu          sync.Mutex
		machines    = make(map[string]flyMachineResponse, numMachines)
		rateLimited = map[string]bool{}
		inFlight    atomic.Int64
		peak        atomic.Int64
	)
	for i := 0; i < numMachines; i++ {
		id := fmt.Sprintf("m_%02d", i)
		m := flyMachineResponse{ID: id, Name: "aegis-burst-" + id, State: "started", Region: "sin"}
		m.Config.Metadata = map[string]string{"aegis_managed": "true", "aegis_node_id": "node_" + id}
		machines[id] = m
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/machines"):
			mu.Lock()
			list := make([]flyMachineResponse, 0, len(machines))
			for _, m := range machines {
				list = append(list, m)
			}
			mu.Unlock()
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodDelete:
			cur := inFlight.Add(1)
			for {
				old := peak.Load()
				if cur <= old || peak.CompareAndSwap(old, cur) {
					break
				}
			}
			defer inFlight.Add(-1)
			// Realistic API latency (>60ms pace interval) so workers genuinely overlap.
			time.Sleep(140 * time.Millisecond)

			parts := strings.Split(r.URL.Path, "/")
			id := parts[len(parts)-1]

			mu.Lock()
			defer mu.Unlock()
			// Simulate 429 once on m_00, 412 (already destroying) on m_01
			if id == "m_00" && !rateLimited[id] {
				rateLimited[id] = true
				w.Header().Set("Retry-After", "0")
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = w.Write([]byte(`{"error":"rate limit"}`))
				return
			}
			if id == "m_01" {
				delete(machines, id)
				w.WriteHeader(http.StatusPreconditionFailed)
				_, _ = w.Write([]byte(`{"error":"failed_precondition: unable to destroy machine"}`))
				return
			}
			delete(machines, id)
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prov := &FlyMachinesProvider{
		AppName: "aegis-burst-workers",
		Token:   "tok",
		BaseURL: srv.URL,
		Client:  srv.Client(),
	}
	ctrl := NewBurstController(prov, BurstConfig{Provider: "fly", MaxMachines: 100})

	destroyed, err := ctrl.DrainAll(context.Background())
	if err != nil {
		t.Fatalf("DrainAll failed: %v", err)
	}
	if destroyed != numMachines {
		t.Fatalf("got destroyed=%d, want %d", destroyed, numMachines)
	}
	if peak.Load() < 2 {
		t.Fatalf("expected parallel drain, got peak concurrency=%d", peak.Load())
	}
	snap := ctrl.Snapshot(context.Background())
	if snap.LastPlan == nil || snap.LastPlan.Tier != "medium" || snap.LastPlan.Workers != 16 {
		t.Fatalf("unexpected LastPlan: %+v", snap.LastPlan)
	}
}

func TestBurstController_BuildSpecForwardsAllowlistedKeysAndNeverLeaksInSnapshot(t *testing.T) {
	t.Setenv("OPENAI_API_KEY", "sk-test-openai-secret")
	t.Setenv("CLAUDE_CODE_OAUTH_TOKEN", "sk-ant-oat01-test-sub-secret")
	t.Setenv("AEGIS_GEMINI_API_KEY", "gm-test-gemini-secret")
	t.Setenv("UNRELATED_ADMIN_SECRET", "must-not-forward")

	prov := &FlyMachinesProvider{AppName: "aegis-burst-workers", Token: "tok"}
	ctrl := NewBurstController(prov, BurstConfig{Provider: "fly", Region: "sin", MaxMachines: 5})

	spec := ctrl.buildSpec()
	if spec.Env["AEGIS_MICROVM_HOST_EXEC"] != "1" {
		t.Fatalf("expected AEGIS_MICROVM_HOST_EXEC=1, got %q", spec.Env["AEGIS_MICROVM_HOST_EXEC"])
	}
	if spec.Env["OPENAI_API_KEY"] != "sk-test-openai-secret" || spec.Env["CODEX_API_KEY"] != "sk-test-openai-secret" {
		t.Fatalf("expected OPENAI_API_KEY forwarded and mirrored to CODEX_API_KEY")
	}
	if spec.Env["CLAUDE_CODE_OAUTH_TOKEN"] != "sk-ant-oat01-test-sub-secret" {
		t.Fatalf("expected CLAUDE_CODE_OAUTH_TOKEN forwarded")
	}
	if spec.Env["AEGIS_GEMINI_API_KEY"] != "gm-test-gemini-secret" {
		t.Fatalf("expected AEGIS_GEMINI_API_KEY forwarded")
	}
	if _, leaked := spec.Env["UNRELATED_ADMIN_SECRET"]; leaked {
		t.Fatalf("non-allowlisted secret must NOT be forwarded into burst spec")
	}

	rawSnap, err := json.Marshal(ctrl.Snapshot(context.Background()))
	if err != nil {
		t.Fatalf("marshal snapshot: %v", err)
	}
	if strings.Contains(string(rawSnap), "sk-test-openai-secret") ||
		strings.Contains(string(rawSnap), "sk-ant-oat01-test-sub-secret") ||
		strings.Contains(string(rawSnap), "gm-test-gemini-secret") {
		t.Fatalf("API key or OAuth token leaked into BurstStatus Snapshot JSON")
	}
}

func TestFlyMachinesProvider_MultiCellSpawnListAndParallelDrain(t *testing.T) {
	cells := ParseFlyCells("aegis-sin-1:sin:25,aegis-sin-2:sin:25,aegis-hkg-1:hkg:25,aegis-nrt-1:nrt:25", "sin")
	if len(cells) != 4 || cells[2].Region != "hkg" || cells[3].Region != "nrt" {
		t.Fatalf("unexpected parsed cells: %+v", cells)
	}

	var (
		mu         sync.Mutex
		byApp      = map[string]map[string]flyMachineResponse{}
		spawnCount = map[string]int{}
		seq        int
	)
	for _, c := range cells {
		byApp[c.AppName] = map[string]flyMachineResponse{}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) < 3 || parts[0] != "apps" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		app := parts[1]
		mu.Lock()
		defer mu.Unlock()
		switch {
		case r.Method == http.MethodPost && len(parts) == 3:
			var req struct {
				Name   string `json:"name"`
				Region string `json:"region"`
				Config struct {
					Env      map[string]string `json:"env"`
					Metadata map[string]string `json:"metadata"`
				} `json:"config"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			seq++
			id := fmt.Sprintf("m_%02d", seq)
			m := flyMachineResponse{ID: id, Name: req.Name, State: "started", Region: req.Region}
			m.Config.Env = req.Config.Env
			m.Config.Metadata = req.Config.Metadata
			byApp[app][id] = m
			spawnCount[app]++
			_ = json.NewEncoder(w).Encode(m)
		case r.Method == http.MethodGet && len(parts) == 3:
			list := make([]flyMachineResponse, 0, len(byApp[app]))
			for _, m := range byApp[app] {
				list = append(list, m)
			}
			_ = json.NewEncoder(w).Encode(list)
		case r.Method == http.MethodDelete && len(parts) == 4:
			delete(byApp[app], parts[3])
			w.WriteHeader(http.StatusOK)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	prov := &FlyMachinesProvider{
		Cells:   cells,
		Token:   "org-tok",
		BaseURL: srv.URL,
		Client:  srv.Client(),
	}
	ctrl := NewBurstController(prov, BurstConfig{
		Provider:       "fly",
		Region:         "sin",
		Image:          "registry.fly.io/aegis-burst-workers:latest",
		CPUs:           2,
		MaxMachines:    100,
		QueueThreshold: 2,
	})

	specs := make([]BurstSpec, 20)
	for i := range specs {
		specs[i] = ctrl.buildSpec()
	}
	plan := ComputeBurstOpPlan(len(specs))
	plan.PaceInterval = 0
	results := RunBurstPool(context.Background(), specs, plan, func(ctx context.Context, s BurstSpec) (BurstInstance, error) {
		return prov.Spawn(ctx, s)
	})
	for i, r := range results {
		if r.Err != nil {
			t.Fatalf("spawn %d failed: %v", i, r.Err)
		}
		if !strings.Contains(r.Value.ID, "/") {
			t.Fatalf("expected cell/id encoding, got %q", r.Value.ID)
		}
	}
	for _, c := range cells {
		if spawnCount[c.AppName] != 5 {
			t.Fatalf("cell %s got %d spawns, want 5 (even distribution)", c.AppName, spawnCount[c.AppName])
		}
	}

	listed, err := prov.List(context.Background())
	if err != nil || len(listed) != 20 {
		t.Fatalf("List across 4 cells: got %d err=%v, want 20", len(listed), err)
	}

	destroyed, err := ctrl.DrainAll(context.Background())
	if err != nil || destroyed != 20 {
		t.Fatalf("DrainAll across 4 cells: got %d err=%v, want 20", destroyed, err)
	}
	listedAfter, _ := prov.List(context.Background())
	if len(listedAfter) != 0 {
		t.Fatalf("expected 0 machines left across all 4 cells, got %d", len(listedAfter))
	}
}
