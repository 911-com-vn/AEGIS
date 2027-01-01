package cluster

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	DefaultBurstMaxMachines    = 5
	DefaultBurstQueueThreshold = 2
	DefaultBurstRegion         = "sin" // Singapore (~30ms from Vietnam)
	DefaultBurstCPUs           = 4
	DefaultBurstMemoryMB       = 8192
	DefaultBurstIdleExitMS     = 180_000 // 3 minutes idle -> self-exit -> auto_destroy
	DefaultBurstMaxLifetime    = 120 * time.Minute
	DefaultBurstOrphanGrace    = 5 * time.Minute
	DefaultBurstSpawnCooldown  = 30 * time.Second
	DefaultBurstNodeWeight     = 20 // Lower than Linux VPS (100) and Windows (52) -> local-first
)

// BurstSpec describes one ephemeral cloud worker machine to spawn.
type BurstSpec struct {
	NodeID   string            `json:"node_id"`
	Name     string            `json:"name"`
	Region   string            `json:"region"`
	CPUs     int               `json:"cpus"`
	MemoryMB int               `json:"memory_mb"`
	Image    string            `json:"image"`
	Labels   []string          `json:"labels"`
	Env      map[string]string `json:"env"`
}

// BurstInstance represents a cloud burst machine managed by a BurstProvider.
type BurstInstance struct {
	ID        string    `json:"id"`
	NodeID    string    `json:"node_id"`
	Name      string    `json:"name,omitempty"`
	Provider  string    `json:"provider"`
	Region    string    `json:"region"`
	State     string    `json:"state"`
	CreatedAt time.Time `json:"created_at"`
}

// BurstProvider abstracts cloud sandbox/microVM backends (Fly.io Machines, Daytona, etc.).
type BurstProvider interface {
	Name() string
	Spawn(ctx context.Context, spec BurstSpec) (BurstInstance, error)
	Destroy(ctx context.Context, instanceID string) error
	List(ctx context.Context) ([]BurstInstance, error)
}

// BurstConfig controls scale-up thresholds, hard caps, and safety timeouts.
type BurstConfig struct {
	Provider       string // "fly" | "daytona" | "" (disabled)
	Region         string
	Image          string
	GatewayURL     string
	NATSURL        string
	NodeToken      string
	TailscaleKey   string // optional ephemeral single-use TS_AUTHKEY
	CPUs           int
	MemoryMB       int
	MaxMachines    int
	QueueThreshold int
	IdleExitMS     int
	MaxLifetime    time.Duration
	OrphanGrace    time.Duration
	SpawnCooldown  time.Duration
}

// BurstConfigFromEnv loads BurstConfig from AEGIS_BURST_* environment variables.
func BurstConfigFromEnv() BurstConfig {
	return BurstConfig{
		Provider:       strings.ToLower(strings.TrimSpace(os.Getenv("AEGIS_BURST_PROVIDER"))),
		Region:         envStrDefault("AEGIS_BURST_REGION", DefaultBurstRegion),
		Image:          strings.TrimSpace(os.Getenv("AEGIS_BURST_IMAGE")),
		GatewayURL:     strings.TrimSpace(os.Getenv("AEGIS_BURST_GATEWAY_URL")),
		NATSURL:        strings.TrimSpace(os.Getenv("AEGIS_BURST_NATS_URL")),
		NodeToken:      strings.TrimSpace(os.Getenv("AEGIS_NODE_TOKEN")),
		TailscaleKey:   strings.TrimSpace(os.Getenv("AEGIS_BURST_TS_AUTHKEY")),
		CPUs:           envIntDefault("AEGIS_BURST_CPUS", DefaultBurstCPUs),
		MemoryMB:       envIntDefault("AEGIS_BURST_MEMORY_MB", DefaultBurstMemoryMB),
		MaxMachines:    envIntDefault("AEGIS_BURST_MAX_MACHINES", DefaultBurstMaxMachines),
		QueueThreshold: envIntDefault("AEGIS_BURST_QUEUE_THRESHOLD", DefaultBurstQueueThreshold),
		IdleExitMS:     envIntDefault("AEGIS_BURST_IDLE_EXIT_MS", DefaultBurstIdleExitMS),
		MaxLifetime:    time.Duration(envIntDefault("AEGIS_BURST_MAX_LIFETIME_MIN", int(DefaultBurstMaxLifetime.Minutes()))) * time.Minute,
		OrphanGrace:    DefaultBurstOrphanGrace,
		SpawnCooldown:  time.Duration(envIntDefault("AEGIS_BURST_SPAWN_COOLDOWN_SEC", int(DefaultBurstSpawnCooldown.Seconds()))) * time.Second,
	}
}

func envStrDefault(key, def string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return def
}

func envIntDefault(key string, def int) int {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return def
}

// BurstStatus is the JSON snapshot returned by GET /api/v1/system/burst.
type BurstStatus struct {
	Enabled        bool            `json:"enabled"`
	Provider       string          `json:"provider"`
	Region         string          `json:"region,omitempty"`
	MaxMachines    int             `json:"max_machines"`
	QueueThreshold int             `json:"queue_threshold"`
	ActiveCount    int             `json:"active_count"`
	SpawnedTotal   int64           `json:"spawned_total"`
	ReapedTotal    int64           `json:"reaped_total"`
	LastError      string          `json:"last_error,omitempty"`
	Instances      []BurstInstance `json:"instances"`
	LastPlan       *BurstOpPlan    `json:"last_plan,omitempty"`
	EvaluatedAt    time.Time       `json:"evaluated_at"`
}

// BurstController orchestrates local-first scale-up and orphan reaping for
// cloud burst worker machines.
type BurstController struct {
	provider BurstProvider
	cfg      BurstConfig
	onAudit  func(action, nodeID, outcome string)

	mu           sync.Mutex
	instances    map[string]BurstInstance // instanceID -> BurstInstance
	lastSpawnAt  time.Time
	spawnedTotal int64
	reapedTotal  int64
	lastError    string
	lastPlan     *BurstOpPlan
}

// NewBurstController constructs a BurstController. If provider is nil, the
// controller operates in disabled/read-only mode safely.
func NewBurstController(provider BurstProvider, cfg BurstConfig) *BurstController {
	if cfg.MaxMachines <= 0 {
		cfg.MaxMachines = DefaultBurstMaxMachines
	}
	if cfg.QueueThreshold <= 0 {
		cfg.QueueThreshold = DefaultBurstQueueThreshold
	}
	if cfg.Region == "" {
		cfg.Region = DefaultBurstRegion
	}
	if cfg.CPUs <= 0 {
		cfg.CPUs = DefaultBurstCPUs
	}
	if cfg.MemoryMB <= 0 {
		cfg.MemoryMB = DefaultBurstMemoryMB
	}
	if cfg.IdleExitMS <= 0 {
		cfg.IdleExitMS = DefaultBurstIdleExitMS
	}
	if cfg.MaxLifetime <= 0 {
		cfg.MaxLifetime = DefaultBurstMaxLifetime
	}
	if cfg.OrphanGrace <= 0 {
		cfg.OrphanGrace = DefaultBurstOrphanGrace
	}
	if cfg.SpawnCooldown <= 0 {
		cfg.SpawnCooldown = DefaultBurstSpawnCooldown
	}
	return &BurstController{
		provider:  provider,
		cfg:       cfg,
		instances: map[string]BurstInstance{},
	}
}

// WithAuditHook attaches an optional audit callback invoked on spawn/reap/drain.
func (c *BurstController) WithAuditHook(fn func(action, nodeID, outcome string)) *BurstController {
	if c != nil {
		c.onAudit = fn
	}
	return c
}

// Enabled reports whether a live burst provider is configured.
func (c *BurstController) Enabled() bool {
	return c != nil && c.provider != nil
}

// Evaluate checks current queue depth against online fleet capacity and spawns
// ephemeral cloud burst workers ONLY when local/fixed nodes have 0 free slots.
func (c *BurstController) Evaluate(ctx context.Context, queueDepth int, nodes []NodeStatus, now time.Time) ([]BurstInstance, error) {
	if !c.Enabled() {
		return nil, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	_, freeSlots := FleetCapacity(nodes)
	if freeSlots > 0 || queueDepth < c.cfg.QueueThreshold {
		return nil, nil
	}

	c.mu.Lock()
	if !c.lastSpawnAt.IsZero() && now.Sub(c.lastSpawnAt) < c.cfg.SpawnCooldown {
		c.mu.Unlock()
		return nil, nil
	}
	active := len(c.instances)
	slotsPerMachine := c.cfg.CPUs
	if slotsPerMachine <= 0 || slotsPerMachine > 4 {
		slotsPerMachine = 4
	}
	need := ComputeScaleUpWave(queueDepth, slotsPerMachine, active, c.cfg.MaxMachines)
	if need <= 0 {
		c.mu.Unlock()
		return nil, nil
	}
	plan := ComputeBurstOpPlan(need)
	c.lastSpawnAt = now
	c.lastPlan = &plan
	c.mu.Unlock()

	specs := make([]BurstSpec, need)
	for i := 0; i < need; i++ {
		specs[i] = c.buildSpec()
	}

	results := RunBurstPool(ctx, specs, plan, func(pCtx context.Context, spec BurstSpec) (BurstInstance, error) {
		return c.provider.Spawn(pCtx, spec)
	})

	var (
		spawned  []BurstInstance
		firstErr error
	)
	for _, res := range results {
		spec := res.Item
		if res.Err != nil {
			if firstErr == nil {
				firstErr = res.Err
			}
			c.mu.Lock()
			c.lastError = res.Err.Error()
			c.mu.Unlock()
			if c.onAudit != nil {
				c.onAudit("cluster.burst.spawn", spec.NodeID, "error: "+res.Err.Error())
			}
			continue
		}
		inst := res.Value
		if inst.NodeID == "" {
			inst.NodeID = spec.NodeID
		}
		if inst.Provider == "" {
			inst.Provider = c.provider.Name()
		}
		if inst.CreatedAt.IsZero() {
			inst.CreatedAt = now
		}
		c.mu.Lock()
		c.instances[inst.ID] = inst
		c.spawnedTotal++
		if firstErr == nil {
			c.lastError = ""
		}
		c.mu.Unlock()
		if c.onAudit != nil {
			c.onAudit("cluster.burst.spawn", inst.NodeID, "ok")
		}
		log.Printf("aegis-burst: spawned %s machine id=%s node=%s region=%s (tier=%s workers=%d)",
			inst.Provider, inst.ID, inst.NodeID, inst.Region, plan.Tier, plan.Workers)
		spawned = append(spawned, inst)
	}
	return spawned, firstErr
}

// ReapOrphans reconciles cloud provider instances against live registry nodes
// and destroys any machine that failed to register past OrphanGrace or exceeded
// MaxLifetime while idle (cost-protection invariant).
func (c *BurstController) ReapOrphans(ctx context.Context, nodes []NodeStatus, now time.Time) (int, error) {
	if !c.Enabled() {
		return 0, nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	listed, err := c.provider.List(ctx)
	if err != nil {
		c.mu.Lock()
		c.lastError = err.Error()
		c.mu.Unlock()
		return 0, err
	}

	onlineByNode := make(map[string]NodeStatus, len(nodes))
	for _, n := range nodes {
		if n.Online {
			onlineByNode[n.NodeID] = n
		}
	}

	// Sync local map with provider ground truth and collect candidates to reap in parallel.
	type reapCandidate struct {
		inst   BurstInstance
		reason string
	}
	alive := make(map[string]BurstInstance, len(listed))
	var toReap []reapCandidate
	for _, inst := range listed {
		if strings.EqualFold(inst.State, "destroyed") || strings.EqualFold(inst.State, "stopped") {
			continue
		}
		age := time.Duration(0)
		if !inst.CreatedAt.IsZero() {
			age = now.Sub(inst.CreatedAt)
		}
		regNode, isOnline := onlineByNode[inst.NodeID]
		if !isOnline && age >= c.cfg.OrphanGrace {
			toReap = append(toReap, reapCandidate{inst: inst, reason: "offline_orphan"})
			continue
		}
		if age >= c.cfg.MaxLifetime && (!isOnline || regNode.ActiveLoad == 0) {
			toReap = append(toReap, reapCandidate{inst: inst, reason: "max_lifetime"})
			continue
		}
		alive[inst.ID] = inst
	}

	reaped := 0
	if len(toReap) > 0 {
		plan := ComputeBurstOpPlan(len(toReap))
		c.mu.Lock()
		c.lastPlan = &plan
		c.mu.Unlock()
		results := RunBurstPool(ctx, toReap, plan, func(pCtx context.Context, cand reapCandidate) (struct{}, error) {
			return struct{}{}, c.provider.Destroy(pCtx, cand.inst.ID)
		})
		for _, res := range results {
			cand := res.Item
			if res.Err != nil {
				log.Printf("aegis-burst: failed to reap %s (%s): %v", cand.inst.ID, cand.reason, res.Err)
				alive[cand.inst.ID] = cand.inst
				continue
			}
			reaped++
			if c.onAudit != nil {
				c.onAudit("cluster.burst.reap", cand.inst.NodeID, cand.reason)
			}
			log.Printf("aegis-burst: reaped %s machine id=%s node=%s reason=%s", cand.inst.Provider, cand.inst.ID, cand.inst.NodeID, cand.reason)
		}
	}

	c.mu.Lock()
	c.instances = alive
	c.reapedTotal += int64(reaped)
	c.mu.Unlock()
	return reaped, nil
}

// DrainAll immediately destroys all active burst machines using an
// auto-calculated parallel worker pool (handles 1..1000+ machines safely).
func (c *BurstController) DrainAll(ctx context.Context) (int, error) {
	if !c.Enabled() {
		return 0, nil
	}
	listed, err := c.provider.List(ctx)
	if err != nil {
		return 0, err
	}
	toDestroy := make([]BurstInstance, 0, len(listed))
	for _, inst := range listed {
		if strings.EqualFold(inst.State, "destroyed") {
			continue
		}
		toDestroy = append(toDestroy, inst)
	}
	if len(toDestroy) == 0 {
		c.mu.Lock()
		c.instances = map[string]BurstInstance{}
		c.mu.Unlock()
		return 0, nil
	}

	plan := ComputeBurstOpPlan(len(toDestroy))
	c.mu.Lock()
	c.lastPlan = &plan
	c.mu.Unlock()

	results := RunBurstPool(ctx, toDestroy, plan, func(pCtx context.Context, inst BurstInstance) (struct{}, error) {
		return struct{}{}, c.provider.Destroy(pCtx, inst.ID)
	})

	destroyed := 0
	var firstErr error
	remaining := map[string]BurstInstance{}
	for _, res := range results {
		inst := res.Item
		if res.Err != nil {
			if firstErr == nil {
				firstErr = res.Err
			}
			remaining[inst.ID] = inst
			continue
		}
		destroyed++
		if c.onAudit != nil {
			c.onAudit("cluster.burst.drain", inst.NodeID, "ok")
		}
	}
	c.mu.Lock()
	c.instances = remaining
	c.reapedTotal += int64(destroyed)
	c.mu.Unlock()
	return destroyed, firstErr
}

// Snapshot returns the current burst controller status for /api/v1/system/burst.
func (c *BurstController) Snapshot(_ context.Context) BurstStatus {
	now := time.Now().UTC()
	if !c.Enabled() {
		return BurstStatus{
			Enabled:     false,
			Provider:    "none",
			Instances:   []BurstInstance{},
			EvaluatedAt: now,
		}
	}
	c.mu.Lock()
	list := make([]BurstInstance, 0, len(c.instances))
	for _, inst := range c.instances {
		list = append(list, inst)
	}
	status := BurstStatus{
		Enabled:        true,
		Provider:       c.provider.Name(),
		Region:         c.cfg.Region,
		MaxMachines:    c.cfg.MaxMachines,
		QueueThreshold: c.cfg.QueueThreshold,
		ActiveCount:    len(list),
		SpawnedTotal:   c.spawnedTotal,
		ReapedTotal:    c.reapedTotal,
		LastError:      c.lastError,
		Instances:      list,
		LastPlan:       c.lastPlan,
		EvaluatedAt:    now,
	}
	c.mu.Unlock()
	sort.Slice(status.Instances, func(i, j int) bool { return status.Instances[i].ID < status.Instances[j].ID })
	return status
}

// burstForwardEnvKeys is the strict allowlist of runtime LLM/Git credentials
// forwarded into ephemeral Firecracker burst microVMs via spec.Env (never
// stored in provider metadata, Snapshot responses, or audit logs).
var burstForwardEnvKeys = []string{
	"OPENAI_API_KEY",
	"CODEX_API_KEY",
	"OPENAI_BASE_URL",
	"ANTHROPIC_API_KEY",
	"ANTHROPIC_AUTH_TOKEN",
	"ANTHROPIC_BASE_URL",
	"ANTHROPIC_MODEL",
	"ANTHROPIC_SMALL_FAST_MODEL",
	"ANTHROPIC_DEFAULT_SONNET_MODEL",
	"ANTHROPIC_DEFAULT_OPUS_MODEL",
	"ANTHROPIC_DEFAULT_HAIKU_MODEL",
	"CLAUDE_CODE_OAUTH_TOKEN",
	"AEGIS_GEMINI_API_KEY",
	"AEGIS_DECISION_ENABLED",
	"AEGIS_DECISION_MODEL",
	"GITHUB_TOKEN",
}

func (c *BurstController) buildSpec() BurstSpec {
	short := shortRandHex(4)
	prov := c.provider.Name()
	nodeID := fmt.Sprintf("node_burst_%s_%s", prov, short)
	labels := []string{"os:linux", "engine:claude", "engine:codex", "engine:acp", "isolation:microvm", "cloud:burst", "provider:" + prov}
	env := map[string]string{
		"AEGIS_NODE_ID":            nodeID,
		"AEGIS_NODE_AUTO_SIZING":   "1",
		"AEGIS_NODE_WEIGHT":        strconv.Itoa(DefaultBurstNodeWeight),
		"AEGIS_BURST_IDLE_EXIT_MS": strconv.Itoa(c.cfg.IdleExitMS),
		"AEGIS_MICROVM_HOST_EXEC":  "1",
		"AEGIS_RUNNER_LABELS":      strings.Join(labels, ","),
	}
	if c.cfg.GatewayURL != "" {
		env["AEGIS_GATEWAY_URL"] = c.cfg.GatewayURL
	}
	if c.cfg.NATSURL != "" {
		env["AEGIS_NATS_URL"] = c.cfg.NATSURL
	}
	if c.cfg.NodeToken != "" {
		env["AEGIS_NODE_TOKEN"] = c.cfg.NodeToken
	}
	if c.cfg.TailscaleKey != "" {
		env["TS_AUTHKEY"] = c.cfg.TailscaleKey
	}
	for _, k := range burstForwardEnvKeys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			env[k] = v
		}
	}
	// codex-cli 0.180+ requires CODEX_API_KEY; mirror OPENAI_API_KEY when unset.
	if env["CODEX_API_KEY"] == "" && env["OPENAI_API_KEY"] != "" {
		env["CODEX_API_KEY"] = env["OPENAI_API_KEY"]
	}
	return BurstSpec{
		NodeID:   nodeID,
		Name:     "aegis-burst-" + short,
		Region:   c.cfg.Region,
		CPUs:     c.cfg.CPUs,
		MemoryMB: c.cfg.MemoryMB,
		Image:    c.cfg.Image,
		Labels:   labels,
		Env:      env,
	}
}

func shortRandHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano()&0xffffffff)
	}
	return hex.EncodeToString(b)
}
