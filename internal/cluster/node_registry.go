// Package cluster tracks node presence and dispatches tasks.
package cluster

import (
	"context"
	"errors"
	"fmt"
	"log"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// MaxRunnerLabels bounds a node's advertised label set (F17 §8.1 / W13).
const MaxRunnerLabels = 64

var (
	defaultCapTracer  = NewCapabilityFallbackTracer()
	defaultRouteCache = NewRouteCache()
)

// DefaultRouteCache returns the hot-path node->gateway route cache (#155).
func DefaultRouteCache() *RouteCache { return defaultRouteCache }

// MaxNodeModels bounds a node's advertised model list (F17-Δ3 ACP discovery).
const MaxNodeModels = 128

// NodeModel describes one selectable model advertised by a node (e.g. via ACP
// `session/new` configOptions).
type NodeModel struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// SanitizeModels trims, dedupes and bounds model entries sent over the tunnel.
func SanitizeModels(models []NodeModel) []NodeModel {
	if len(models) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(models))
	out := make([]NodeModel, 0, len(models))
	for _, m := range models {
		id := strings.TrimSpace(m.ID)
		if id == "" || len(id) > 128 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		name := strings.TrimSpace(m.Name)
		if name == "" {
			name = id
		}
		if len(name) > 160 {
			name = name[:160]
		}
		out = append(out, NodeModel{ID: id, Name: name})
		if len(out) >= MaxNodeModels {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// reRunnerLabel accepts safe label tokens such as "linux", "docker",
// "gpu:a100" or the W13 isolation markers "isolation:gvisor"/"isolation:microvm".
var reRunnerLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9._:/-]{0,63}$`)

// NodeStatus describes a node's current state.
type NodeStatus struct {
	NodeID       string    `json:"node_id"`
	Online       bool      `json:"online"`
	ActiveLoad   int       `json:"active_load"` // active tasks
	LastHeartbeat time.Time `json:"last_heartbeat"`
	Workspaces   []string  `json:"workspaces,omitempty"` // node's workspaces
	Active       bool      `json:"active"`               // F9.1 standby; false = do not dispatch
	// Labels are the node's advertised runner labels (F17 §8.1 / W13),
	// e.g. ["linux","docker","isolation:gvisor"]. PickNodeFor subset-matches them.
	Labels       []string    `json:"labels,omitempty"`
	Models       []NodeModel `json:"models,omitempty"`
	DefaultModel string      `json:"default_model,omitempty"`
	// ConfirmsDispatch is set for nodes that ask for a run before starting it
	// (internal/queue/confirm.go).
	ConfirmsDispatch bool `json:"-"`

	// Smart multi-node scheduling capacity & live health telemetry:
	// MaxConcurrency caps simultaneous runs (0 = legacy unbounded).
	// Weight breaks load-ratio ties in favor of faster/preferred nodes (e.g. Linux native = 100, Windows WSL2 = 50).
	MaxConcurrency        int     `json:"max_concurrency,omitempty"`
	Weight                int     `json:"weight,omitempty"`
	CPUPct                float64 `json:"cpu_pct,omitempty"`
	RAMUsedPct            float64 `json:"ram_used_pct,omitempty"`
	DiskFreeBytes         int64   `json:"disk_free_bytes,omitempty"`
	ReapedContainersTotal int64   `json:"reaped_containers_total,omitempty"`

	// Per-node infra circuit breaker (OpenBot pattern): consecutive infra failures
	// place a degraded node in temporary cooldown so it cannot blackhole work items.
	ConsecutiveInfraFailures int       `json:"consecutive_infra_failures,omitempty"`
	CooldownUntil            time.Time `json:"cooldown_until,omitempty"`
}

const (
	// MaxNodeConcurrency bounds advertised per-node concurrency caps.
	MaxNodeConcurrency = 64
	// MaxNodeWeight bounds advertised per-node scheduling priority weights.
	MaxNodeWeight = 1000
	// DefaultNodeRAMHardLimitPct skips dispatching to nodes at or above 92% RAM used.
	DefaultNodeRAMHardLimitPct = 92.0
	// DefaultNodeRAMSoftLimitPct starts penalizing nodes above 75% RAM used.
	DefaultNodeRAMSoftLimitPct = 75.0
	// DefaultNodeMinFreeDiskBytes skips dispatching to nodes with < 2 GiB free disk.
	DefaultNodeMinFreeDiskBytes int64 = 2 * 1024 * 1024 * 1024
	// DefaultInfraCircuitThreshold trips a node's cooldown after 3 consecutive infra failures.
	DefaultInfraCircuitThreshold = 3
	// DefaultInfraCooldown is the temporary isolation window for a tripping node.
	DefaultInfraCooldown = 2 * time.Minute
)

// SanitizeLabels trims, lowercases, dedupes and bounds runner labels. Invalid
// tokens are dropped rather than trusted, because labels come off the tunnel.
func SanitizeLabels(labels []string) []string {
	if len(labels) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(labels))
	out := make([]string, 0, len(labels))
	for _, raw := range labels {
		l := strings.ToLower(strings.TrimSpace(raw))
		if l == "" || !reRunnerLabel.MatchString(l) {
			continue
		}
		if _, dup := seen[l]; dup {
			continue
		}
		seen[l] = struct{}{}
		out = append(out, l)
		if len(out) >= MaxRunnerLabels {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// hasAllLabels reports whether nodeLabels is a superset of wanted (both already
// sanitized/lowercased). Empty wanted matches every node.
func hasAllLabels(nodeLabels, wanted []string) bool {
	if len(wanted) == 0 {
		return true
	}
	set := make(map[string]struct{}, len(nodeLabels))
	for _, l := range nodeLabels {
		set[l] = struct{}{}
	}
	for _, w := range wanted {
		if _, ok := set[w]; !ok {
			return false
		}
	}
	return true
}

// RunPlacement tracks which run is on which node. A run whose node
// goes offline while the run is still active becomes "orphaned" (the
// P2-F2-T3 emission). The placement is removed from the index when
// the run reaches a terminal state (F2 already does this on the
// node's run completion webhook).
type RunPlacement struct {
	RunID    string    `json:"run_id"`
	NodeID   string    `json:"node_id"`
	StartedAt time.Time `json:"started_at"`
}

// Registry is a thread-safe in-memory node table.
type Registry struct {
	mu    sync.RWMutex
	nodes map[string]NodeStatus
}

func NewRegistry() *Registry {
	return &Registry{nodes: map[string]NodeStatus{}}
}

// Upsert inserts or updates a node's status.
func (r *Registry) Upsert(s NodeStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nodes[s.NodeID] = s
}

// Register marks a node online. New nodes start Active=true; existing
// nodes keep their Active flag.
func (r *Registry) Register(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		r.nodes[nodeID] = NodeStatus{NodeID: nodeID, Online: true, Active: true, LastHeartbeat: now}
		return
	}
	s.Online = true
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// SetModels stores a node's sanitized advertised model catalog (F17-Δ3).
func (r *Registry) SetModels(nodeID string, models []NodeModel, defaultModel string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	if clean := SanitizeModels(models); len(clean) > 0 {
		s.Models = clean
	}
	def := strings.TrimSpace(defaultModel)
	if len(def) > 128 {
		def = def[:128]
	}
	if def != "" {
		s.DefaultModel = def
	}
	r.nodes[nodeID] = s
}

// TouchHeartbeat refreshes Online + LastHeartbeat without changing Active.
func (r *Registry) TouchHeartbeat(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Online = true
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// SetLabels replaces a node's advertised runner labels (sanitized). Unknown
// nodes are a no-op, mirroring SetActive. An empty slice clears the labels.
func (r *Registry) SetLabels(nodeID string, labels []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Labels = SanitizeLabels(labels)
	r.nodes[nodeID] = s
}

// RegisterNode is Register with what the node says about itself. It is one step,
// so that no run is sent to a node before its labels are known.
func (r *Registry) RegisterNode(nodeID string, now time.Time, labels []string, confirmsDispatch bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		s = NodeStatus{NodeID: nodeID, Active: true}
	}
	s.Online, s.LastHeartbeat = true, now
	s.Labels, s.ConfirmsDispatch = SanitizeLabels(labels), confirmsDispatch
	r.nodes[nodeID] = s
}

// awayNodeFits reports whether a known node that is offline or on standby could
// run this.
func (r *Registry) awayNodeFits(labels []string, engine string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, s := range r.nodes {
		have := SanitizeLabels(s.Labels)
		if (!s.Online || !s.Active) && hasAllLabels(have, labels) && nodeSupportsEngine(have, engine) {
			return true
		}
	}
	return false
}

// SetCapacity records a node's clamped concurrency cap and scheduling weight.
func (r *Registry) SetCapacity(nodeID string, maxConcurrency, weight int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	if maxConcurrency < 0 {
		maxConcurrency = 0
	}
	if maxConcurrency > MaxNodeConcurrency {
		maxConcurrency = MaxNodeConcurrency
	}
	if weight < 0 {
		weight = 0
	}
	if weight > MaxNodeWeight {
		weight = MaxNodeWeight
	}
	s.MaxConcurrency = maxConcurrency
	s.Weight = weight
	r.nodes[nodeID] = s
}

// UpdateMetrics records the latest host CPU/RAM/disk sample from a node's
// identity or heartbeat frame so the dispatcher can avoid overloaded hosts.
func (r *Registry) UpdateMetrics(nodeID string, cpuPct, ramUsedPct float64, diskFreeBytes int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	if cpuPct >= 0 {
		s.CPUPct = cpuPct
	}
	if ramUsedPct >= 0 {
		s.RAMUsedPct = ramUsedPct
	}
	if diskFreeBytes >= 0 {
		s.DiskFreeBytes = diskFreeBytes
	}
	r.nodes[nodeID] = s
}

// SetActiveLoad records the node daemon's live active-run count from its
// identity or heartbeat telemetry so /api/v1/nodes, load-ratio scoring, and
// capacity checks reflect real concurrency instead of staying at 0.
func (r *Registry) SetActiveLoad(nodeID string, activeLoad int) {
	if activeLoad < 0 {
		activeLoad = 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.ActiveLoad = activeLoad
	r.nodes[nodeID] = s
}

// UpdateReapedContainers updates the monotonic orphan-container reap counter
// reported by a node daemon and returns the positive delta since the previous
// sample (0 on first sight or reset) so Prometheus counters increment cleanly.
func (r *Registry) UpdateReapedContainers(nodeID string, total int64) int64 {
	if total < 0 {
		return 0
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return 0
	}
	var delta int64
	if total > s.ReapedContainersTotal {
		delta = total - s.ReapedContainersTotal
	}
	s.ReapedContainersTotal = total
	r.nodes[nodeID] = s
	return delta
}

// RecordInfraFailure increments a node's consecutive infrastructure failure
// counter and opens a temporary cooldown once DefaultInfraCircuitThreshold is reached.
func (r *Registry) RecordInfraFailure(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.ConsecutiveInfraFailures++
	if s.ConsecutiveInfraFailures >= DefaultInfraCircuitThreshold {
		s.CooldownUntil = now.Add(DefaultInfraCooldown)
	}
	r.nodes[nodeID] = s
}

// RecordRunSuccess resets a node's infra failure counter and clears cooldown.
func (r *Registry) RecordRunSuccess(nodeID string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.ConsecutiveInfraFailures = 0
	s.CooldownUntil = time.Time{}
	r.nodes[nodeID] = s
}

// SetActive is the only production writer of Active. Unknown nodes are a no-op.
func (r *Registry) SetActive(nodeID string, active bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Active = active
	r.nodes[nodeID] = s
}

// SetOffline marks the node offline without touching Active.
func (r *Registry) SetOffline(nodeID string, now time.Time) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.nodes[nodeID]
	if !ok {
		return
	}
	s.Online = false
	s.LastHeartbeat = now
	r.nodes[nodeID] = s
}

// Get returns a copy of the node status.
func (r *Registry) Get(nodeID string) (NodeStatus, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	s, ok := r.nodes[nodeID]
	return s, ok
}

// Online returns all currently-online nodes.
func (r *Registry) Online() []NodeStatus {
	r.mu.RLock()
	defer r.mu.RUnlock()
	var out []NodeStatus
	for _, s := range r.nodes {
		if s.Online {
			out = append(out, s)
		}
	}
	return out
}

// RunIndex is a thread-safe map of run_id → placement.
type RunIndex struct {
	mu sync.RWMutex
	runs map[string]RunPlacement
}

func NewRunIndex() *RunIndex {
	return &RunIndex{runs: map[string]RunPlacement{}}
}

// Put records a placement. Idempotent: re-issuing the same run_id
// overwrites the prior placement (e.g. a node migration).
func (i *RunIndex) Put(p RunPlacement) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.runs[p.RunID] = p
}

// Remove drops a run from the index. Idempotent: removing a non-existent
// run is a no-op (the run already completed and the index was cleared
// at completion time).
func (i *RunIndex) Remove(runID string) {
	i.mu.Lock()
	defer i.mu.Unlock()
	delete(i.runs, runID)
}

// Get returns the current placement for run_id.
func (i *RunIndex) Get(runID string) (RunPlacement, bool) {
	i.mu.RLock()
	defer i.mu.RUnlock()
	p, ok := i.runs[runID]
	return p, ok
}

// All returns every active placement (snapshot copy).
func (i *RunIndex) All() []RunPlacement {
	i.mu.RLock()
	defer i.mu.RUnlock()
	out := make([]RunPlacement, 0, len(i.runs))
	for _, p := range i.runs {
		out = append(out, p)
	}
	return out
}

// SweepOrphans finds runs whose node is currently offline and returns
// them as candidates for `run.orphaned` emission. The Registry's
// SweepOffline is invoked as part of the check; the returned placements
// are removed from the RunIndex as a side effect (caller emits
// run.orphaned and re-queues the run for a healthy node).
//
// P2-F2-T3: this is the testable seam for the F0-F11 review item
// "T3 run.orphaned unimplemented". Production wires a periodic
// goroutine around this call; the test calls it directly.
func (i *RunIndex) SweepOrphans(reg *Registry, heartbeatAge time.Duration, now time.Time) []RunPlacement {
	offline := map[string]bool{}
	reg.mu.RLock()
	for id, n := range reg.nodes {
		if !n.Online && now.Sub(n.LastHeartbeat) >= heartbeatAge {
			offline[id] = true
		}
	}
	reg.mu.RUnlock()

	i.mu.Lock()
	defer i.mu.Unlock()
	var orphans []RunPlacement
	for id, p := range i.runs {
		if offline[p.NodeID] {
			orphans = append(orphans, p)
			delete(i.runs, id)
		}
	}
	return orphans
}

// ErrNoMatchingNode is returned when active online nodes exist but none
// advertise every runner label the dispatch requires (F17 §11
// E_NO_MATCHING_NODE). It is deliberately distinct from ErrNoNodesAvailable so
// callers can tell a capacity problem from a placement mismatch.
var ErrNoMatchingNode = errors.New("no node matches runner labels")

// ErrMatchingNodeAway is the ErrNoMatchingNode that can pass by itself: a node
// that matches is known, but offline or on standby.
var ErrMatchingNodeAway = fmt.Errorf("%w: the one that does is away", ErrNoMatchingNode)

// PickNodeFor returns the least-loaded online, active node whose Labels are a
// superset of labels (F17 §8.1). An empty label list behaves like PickNode.
// Nodes that do not match are skipped, never used as a fallback: silently
// downgrading isolation/labels is forbidden (W13).
func (d *Dispatcher) PickNodeFor(ctx context.Context, labels []string) (string, error) {
	return d.PickNodeForEngine(ctx, labels, "")
}

// nodeDeclaresEngineLabel reports whether a sanitized label set explicitly
// restricts the node to specific engine(s) via `engine:*`.
func nodeDeclaresEngineLabel(labels []string) bool {
	for _, l := range labels {
		if strings.HasPrefix(l, "engine:") {
			return true
		}
	}
	return false
}

// nodeSupportsEngine reports whether a node with sanitized labels can execute
// `engine`. Nodes declaring no `engine:*` label are treated as generic
// (preserving single-node / test setups). Nodes declaring `engine:*` must
// match `engine:<engine>` (or the bare engine label for `acp`).
func nodeSupportsEngine(labels []string, engine string) bool {
	eng := strings.ToLower(strings.TrimSpace(engine))
	if eng == "" || !nodeDeclaresEngineLabel(labels) {
		return true
	}
	wantEngine := "engine:" + eng
	for _, l := range labels {
		if l == wantEngine || (eng == "acp" && l == "acp") {
			return true
		}
	}
	return false
}

// PickNodeForEngine returns the least-loaded online, active node whose Labels
// are a superset of labels AND support `engine`. If any online node restricts
// itself via `engine:*`, a task targeting `claude` will never be routed to a
// node advertising only `engine:agy` or `engine:opencode`.
func (d *Dispatcher) PickNodeForEngine(ctx context.Context, labels []string, engine string) (string, error) {
	return d.PickNodeExcept(ctx, labels, engine, nil)
}

// nodeDispatchScore computes a lower-is-better scheduling score for an eligible
// node. Legacy nodes with MaxConcurrency==0, Weight==0, RAMUsedPct==0 reduce to
// exact ActiveLoad ordering, preserving deterministic backward compatibility.
func nodeDispatchScore(s NodeStatus) float64 {
	var loadRatio float64
	if s.MaxConcurrency > 0 {
		loadRatio = float64(s.ActiveLoad) / float64(s.MaxConcurrency)
	} else {
		loadRatio = float64(s.ActiveLoad)
	}
	var ramPenalty float64
	if s.RAMUsedPct > DefaultNodeRAMSoftLimitPct {
		ramPenalty = (s.RAMUsedPct - DefaultNodeRAMSoftLimitPct) / 100.0
	}
	weightBonus := float64(s.Weight) / 10000.0
	return loadRatio + ramPenalty - weightBonus
}

func nodeResourceHealthy(s NodeStatus) bool {
	if s.MaxConcurrency > 0 && s.ActiveLoad >= s.MaxConcurrency {
		return false
	}
	if s.RAMUsedPct >= DefaultNodeRAMHardLimitPct {
		return false
	}
	if s.DiskFreeBytes > 0 && s.DiskFreeBytes < DefaultNodeMinFreeDiskBytes {
		return false
	}
	return true
}

// PickNodeExcept is PickNodeForEngine without the nodes in except.
func (d *Dispatcher) PickNodeExcept(_ context.Context, labels []string, engine string, except map[string]bool) (string, error) {
	wanted := SanitizeLabels(labels)
	eng := strings.ToLower(strings.TrimSpace(engine))
	nodes := d.reg.Online()
	now := time.Now()
	// Deterministic selection: node_id breaks equal-score ties instead of map order.
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].NodeID < nodes[j].NodeID })

	best := ""
	bestScore := 0.0
	hasBest := false
	// Half-open fallback: if every matching healthy node is currently in infra
	// cooldown, still allow the best cooldown node to take a probe run rather
	// than permanently stalling the queue.
	fallback := ""
	fallbackScore := 0.0
	hasFallback := false
	activeSeen := false

	for _, s := range nodes {
		if !s.Active || except[s.NodeID] {
			continue
		}
		activeSeen = true
		nodeLabels := SanitizeLabels(s.Labels)
		if !hasAllLabels(nodeLabels, wanted) {
			if len(wanted) > 0 && defaultCapTracer.ShouldLog(s.NodeID, strings.Join(wanted, ",")) {
				log.Printf("cluster: node %s missing required capability labels %v", s.NodeID, wanted)
			}
			continue
		}
		if !nodeSupportsEngine(nodeLabels, eng) {
			if eng != "" && defaultCapTracer.ShouldLog(s.NodeID, "engine:"+eng) {
				log.Printf("cluster: node %s does not support engine %q (labels=%v)", s.NodeID, eng, nodeLabels)
			}
			continue
		}
		if !nodeResourceHealthy(s) {
			continue
		}
		score := nodeDispatchScore(s)
		if !s.CooldownUntil.IsZero() && now.Before(s.CooldownUntil) {
			if !hasFallback || score < fallbackScore {
				fallbackScore = score
				fallback = s.NodeID
				hasFallback = true
			}
			continue
		}
		if !hasBest || score < bestScore {
			bestScore = score
			best = s.NodeID
			hasBest = true
		}
	}
	if best == "" && fallback != "" {
		best = fallback
	}
	if best == "" {
		if !activeSeen {
			return "", ErrNoNodesAvailable
		}
		if d.reg.awayNodeFits(wanted, eng) {
			return "", ErrMatchingNodeAway
		}
		return "", ErrNoMatchingNode
	}
	defaultRouteCache.Set(best, "gateway-primary")
	return best, nil
}

// SweepOffline marks nodes as offline if their last heartbeat is older
// than `timeout`. Returns the IDs of nodes that transitioned.
func (r *Registry) SweepOffline(timeout time.Duration) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var changed []string
	cutoff := time.Now().Add(-timeout)
	for id, s := range r.nodes {
		if s.Online && s.LastHeartbeat.Before(cutoff) {
			s.Online = false
			r.nodes[id] = s
			changed = append(changed, id)
		}
	}
	return changed
}

// NodeFit reports whether one node can be dispatched to, and whether it
// satisfies the labels and engine of a run.
func (d *Dispatcher) NodeFit(nodeID string, labels []string, engine string) (available, capable bool) {
	s, ok := d.reg.Get(nodeID)
	if !ok || !s.Online || !s.Active {
		return false, false
	}
	have := SanitizeLabels(s.Labels)
	return true, hasAllLabels(have, SanitizeLabels(labels)) && nodeSupportsEngine(have, strings.ToLower(strings.TrimSpace(engine)))
}
