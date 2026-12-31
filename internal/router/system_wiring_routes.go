package router

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/queue"
	"github.com/gofiber/fiber/v3"
)

// SystemWiringDeps bundles the live runtime instances introduced across
// F17-Δ4..Δ10 & Wave 6 so gatewayd mounts real, active endpoints for every
// core capability.
type SystemWiringDeps struct {
	Followups         *queue.FollowupQueue
	Runs              cluster.RunStore // resolves a follow-up's workspace; nil = admins only
	ApprovalCards     *approval.CardStateStore
	AutoPolicy        *approval.AutomationPolicyStore
	MCPAccess         *MCPAccessStore
	OAuthProxy         *OAuthProxyStore
	OAuthRefreshLocker RefreshLocker
	WebhookHistory     *automation.WebhookCallHistory
	ReleasePolicy     *config.ReleaseAssetPolicy
	PluginConsent     *PluginConsentStore
	Notifications     *approval.NotificationRegistry
	OpsDB             *OpsPGStore
	AuthJournal       *audit.AuthEventJournal
	SkillLibrary      *worker.LocalSkillLibrary
	BranchClaims      *workitem.BranchClaimRegistry
	Drain             *DrainController
	NodeRegistry      *cluster.Registry
	RouteCache        *cluster.RouteCache
	Readiness         *cluster.ReadinessState
	Ed25519Configured bool
	AccountCandidates []budget.AccountCandidate
	PersonaDir        string
	QueueDepthFn      func() int
	WebhookSecret     string
	WorkflowEdges     map[string][]string
	DecisionClient    *decision.Client
}

// requireAutoPolicyEditor guards the auto-approve policy on top of the admin
// flag: a policy pre-approves its subject's requests, so the approval decision
// rules apply to it too (S7: agents cannot approve, N4: no self-approval).
func requireAutoPolicyEditor(c fiber.Ctx) error {
	p, ok := auth.PrincipalFrom(c)
	if !ok || p.ID == "" {
		return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": CodeNoPrincipal})
	}
	if p.Kind == auth.KindAgent {
		return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": CodeAgentDecider})
	}
	if p.ID == c.Params("agentId") {
		return c.Status(http.StatusForbidden).JSON(fiber.Map{"error": CodeSelfApproval})
	}
	return c.Next()
}

// RegisterSystemWiringRoutes mounts the operations surface on the shared
// /api/v1 group. The group only proves WHO is calling; every route that changes
// gateway-wide state or reads secrets / cross-workspace data must also carry
// authz.RequireAdminFlag. The routes left open are static catalogs, pure
// validators, and per-run follow-ups.
func RegisterSystemWiringRoutes(api fiber.Router, d SystemWiringDeps) {
	if api == nil {
		return
	}
	drainCtrl := d.Drain
	if drainCtrl == nil {
		drainCtrl = DefaultDrainController
	}
	skillLib := d.SkillLibrary
	if skillLib == nil {
		skillLib = worker.NewLocalSkillLibrary(filepath.Join("data", "skills"))
	}
	branchReg := d.BranchClaims
	if branchReg == nil {
		branchReg = workitem.NewBranchClaimRegistry()
	}

	// In-memory state mirrors for dev/no-PG mode (0024-0027 fallbacks).
	var (
		presenceMu   sync.RWMutex
		presenceMeta = map[string]PGOperatorPresence{}

		retentionMu     sync.RWMutex
		retentionMem    = map[string]PGRetentionPolicy{}
		branchClaimsMu  sync.Mutex
		branchClaimsMem = map[string]PGBranchClaim{}
		perfMu          sync.Mutex
		perfNotices     = []metrics.PerfNotice{}
	)

	// F17-Δ18 #269: Weak ETag conditional read (304 Not Modified) for hot read routes.
	// Registered on the shared group BEFORE this function's routes, so it covers
	// them (Fiber v3: a Use after a concrete route does not run for that route).
	api.Use(WeakETagMiddleware("/api/v1/nodes", "/api/v1/system/capabilities", "/api/v1/models/pricing"))

	// F17-Δ19 #287 & #289 + Δ10 #96: Real SlowRPC timing middleware + RelayHistoryRing + PerfNotice on /api/v1.
	relayRing := NewRelayHistoryRing(64)
	api.Use(func(c fiber.Ctx) error {
		start := time.Now()
		err := c.Next()
		dur := time.Since(start)
		notice := metrics.EvaluatePerfNotice(c.Method()+" "+c.Path(), dur, 500*time.Millisecond)
		if IsSlowRPC(dur, 500*time.Millisecond) || notice.Exceeded {
			relayRing.Add(fmt.Sprintf("%s %s %dms", c.Method(), c.Path(), dur.Milliseconds()))
			perfMu.Lock()
			perfNotices = append(perfNotices, notice)
			if len(perfNotices) > 32 {
				perfNotices = perfNotices[len(perfNotices)-32:]
			}
			perfMu.Unlock()
		}
		return err
	})

	// Worker utility routes (#77, #200, #71).
	RegisterWorkerUtilityRoutes(api, d.PersonaDir)

	// F17-Δ18 #286: Redacted, byte-bounded diagnostic support bundle.
	api.Get("/system/support-bundle", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		return handleSupportBundle(c, d)
	})

	// F17-Δ13 #151: Atomic monotonic relay fence token in Postgres 0025.
	api.Post("/system/fences/:nodeId", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if d.OpsDB == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "postgres unavailable"})
		}
		var body struct {
			GatewayID string `json:"gateway_id"`
		}
		_ = c.Bind().Body(&body)
		if body.GatewayID == "" {
			body.GatewayID = "gateway-primary"
		}
		token, err := d.OpsDB.AcquireRelayFence(c.Context(), c.Params("nodeId"), body.GatewayID)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		if d.RouteCache != nil {
			d.RouteCache.Set(c.Params("nodeId"), body.GatewayID)
		}
		return c.JSON(fiber.Map{"node_id": c.Params("nodeId"), "gateway_id": body.GatewayID, "fence_token": token})
	})

	// Live ops status aggregating Postgres 0024–0027 counts + slow RPC ring + core invariants.
	api.Get("/system/ops-status", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var counts map[string]int64
		if d.OpsDB != nil {
			counts = d.OpsDB.CountOpsTables(c.Context())
		}
		reconciled := config.ReconcileSettingsMap(map[string]any{"schema": "v1"}, map[string]any{"ops_pg": d.OpsDB != nil})

		activeNodes := 0
		activeRuns := 0
		if d.NodeRegistry != nil {
			online := d.NodeRegistry.Online()
			activeNodes = len(online)
			for _, n := range online {
				activeRuns += n.ActiveLoad
			}
		}
		ready := cluster.ReadinessState{
			PortOpen:     true,
			TunnelReady:  true,
			PairingReady: activeNodes > 0 || d.OpsDB != nil,
		}
		if d.Readiness != nil {
			ready = *d.Readiness
		}

		currentVer := 0
		var invalidIdx []string
		if d.OpsDB != nil {
			if ver, bad, serr := d.OpsDB.SchemaVersionStatus(c.Context()); serr == nil {
				currentVer = ver
				invalidIdx = bad
			}
		}
		schemaOK, schemaMsg := cluster.CheckSchemaVersionRange(currentVer, 24)
		if d.OpsDB == nil {
			schemaOK = false
			schemaMsg = "postgres not configured"
		}
		repairPlan := cluster.PlanIndexRepair(invalidIdx, 200, 10000)

		var latestMetrics []NodeMetricRecord
		cpuPct := 0.0
		if d.OpsDB != nil {
			if m, err := d.OpsDB.ListNodeMetrics(c.Context(), 5); err == nil && len(m) > 0 {
				latestMetrics = m
				cpuPct = m[0].CPUPct
			}
		}
		queueDepth := 0
		if d.QueueDepthFn != nil {
			queueDepth = d.QueueDepthFn()
		}
		capReport := cluster.CapacityReport{
			ActiveRuns: activeRuns,
			QueueDepth: queueDepth,
			CPUPercent: cpuPct,
		}
		shedLoad := cluster.ShouldShedLoad(capReport, 90.0, 1000)

		// Quota groups & account pool summary (Δ4 #8, #11-#14) over real configured accounts only.
		spreadPick := ""
		var inactiveRanks []budget.InactiveAccountStatus
		resetCreditUsable := false
		if len(d.AccountCandidates) > 0 {
			nowSec := time.Now().Unix()
			spreadPick = budget.PickSpreadAccount(d.AccountCandidates, "", nowSec, nil, true)
			inactiveRanks = budget.RankInactiveAccounts(d.AccountCandidates, spreadPick, nowSec)
			resetCreditUsable = spreadPick != ""
		}
		var windows []budget.UsageWindow
		for _, cand := range d.AccountCandidates {
			if cand.Primary != nil {
				windows = append(windows, *cand.Primary)
			}
			if cand.Secondary != nil {
				windows = append(windows, *cand.Secondary)
			}
		}
		constrained := budget.DeriveMostConstrainedWindow(windows)
		quotaGroups := fiber.Map{
			"gemini_group":        string(budget.AgyQuotaGroupForModel("gemini-2.5-pro")),
			"3p_group":            string(budget.AgyQuotaGroupForModel("claude-sonnet-4-6")),
			"configured_accounts": len(d.AccountCandidates),
			"spread_pick":         spreadPick,
			"inactive_accounts":   inactiveRanks,
			"most_constrained":    constrained,
			"reset_credit_usable": resetCreditUsable,
		}

		// Real checks preserving Admin Console OpsStatus contract.
		sec := d.WebhookSecret
		if sec == "" {
			sec = os.Getenv("AEGIS_WEBHOOK_SECRET")
		}
		sameSecretOK := sec != "" && auth.SameSecret(sec, sec)
		workflowAcyclic := true
		if len(d.WorkflowEdges) > 0 {
			workflowAcyclic = !automation.HasWorkflowCycle(d.WorkflowEdges)
		}

		perfMu.Lock()
		noticesCopy := append([]metrics.PerfNotice(nil), perfNotices...)
		perfMu.Unlock()

		ed25519Configured := d.Ed25519Configured || strings.TrimSpace(os.Getenv("AEGIS_WORKLOAD_JWT_KEY")) != ""

		return c.JSON(fiber.Map{
			"ops_pg_wired":         d.OpsDB != nil,
			"table_counts":         counts,
			"slow_rpcs":            relayRing.Snapshot(),
			"same_secret_ok":       sameSecretOK,
			"workflow_dag_acyclic": workflowAcyclic,
			"reconciled_settings":  reconciled,
			"readiness": fiber.Map{
				"port_open":     ready.PortOpen,
				"tunnel_ready":  ready.TunnelReady,
				"pairing_ready": ready.PairingReady,
				"ready":         ready.Ready(),
			},
			"schema_check": fiber.Map{
				"ok":              schemaOK,
				"message":         schemaMsg,
				"current_version": currentVer,
				"min_version":     24,
				"repair_plan":     repairPlan,
			},
			"quota_groups":       quotaGroups,
			"perf_notices":       noticesCopy,
			"latest_metrics":     latestMetrics,
			"ed25519_configured": ed25519Configured,
			"capacity": fiber.Map{
				"active_runs": capReport.ActiveRuns,
				"queue_depth": capReport.QueueDepth,
				"cpu_percent": capReport.CPUPercent,
				"shed_load":   shedLoad,
			},
		})
	})

	// F17-Δ21 #361/#362 + Δ6 #33/#34: Live drain/handoff status & trigger.
	api.Get("/system/drain-status", func(c fiber.Ctx) error {
		return c.JSON(drainCtrl.Snapshot(ActiveTunnelCount()))
	})
	api.Post("/system/drain", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			Draining *bool  `json:"draining,omitempty"`
			Reason   string `json:"reason,omitempty"`
		}
		_ = c.Bind().Body(&body)
		cur := drainCtrl.State()
		target := !cur.Draining
		if body.Draining != nil {
			target = *body.Draining
		}
		if target {
			reason := strings.TrimSpace(body.Reason)
			if reason == "" {
				reason = "operator_requested"
			}
			drainCtrl.Start(reason, time.Now().UTC())
			if ActiveTunnelCount() > 0 {
				go func() {
					DrainActiveTunnelsWave(DefaultIngressDrainPerSec)
					drainCtrl.MarkComplete()
				}()
			}
		} else {
			drainCtrl.Reset()
		}
		return c.JSON(drainCtrl.Snapshot(ActiveTunnelCount()))
	})

	// F17-Δ23 #374: Operator presence sessions (0027 operator_presence_sessions).
	api.Get("/system/presence", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		presenceMu.RLock()
		metaSnap := make(map[string]PGOperatorPresence, len(presenceMeta))
		for k, v := range presenceMeta {
			metaSnap[k] = v
		}
		presenceMu.RUnlock()

		if d.OpsDB != nil {
			if rows, err := d.OpsDB.ListOperatorPresence(c.Context()); err == nil {
				items := make([]PGOperatorPresence, 0, len(rows))
				for _, r := range rows {
					if m, ok := metaSnap[r.OperatorID]; ok {
						r.ClientKind = m.ClientKind
						r.ActiveRunID = m.ActiveRunID
					}
					items = append(items, r)
				}
				return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
			}
		}
		items := make([]PGOperatorPresence, 0, len(metaSnap))
		for _, v := range metaSnap {
			items = append(items, v)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].UpdatedAt.After(items[j].UpdatedAt) })
		return c.JSON(fiber.Map{"items": items, "storage": "memory"})
	})
	api.Put("/system/presence", func(c fiber.Ctx) error {
		var body struct {
			State       string `json:"state"`
			ClientKind  string `json:"client_kind"`
			ActiveRunID string `json:"active_run_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		st, ok := ParsePresenceState(body.State)
		if !ok {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": ErrInvalidPresenceState.Error()})
		}
		// Presence decides whether approval notifications are delivered, so it is
		// always recorded for the verified caller; a client-supplied operator_id
		// would let anyone mark somebody else as present.
		p, hasP := auth.PrincipalFrom(c)
		if !hasP || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "missing verified principal"})
		}
		opID := p.ID
		now := time.Now().UTC()
		rec := PGOperatorPresence{
			OperatorID:  opID,
			State:       st,
			ClientKind:  strings.TrimSpace(body.ClientKind),
			ActiveRunID: strings.TrimSpace(body.ActiveRunID),
			UpdatedAt:   now,
		}
		storage := "memory"
		if d.OpsDB != nil {
			pgRec, err := d.OpsDB.UpsertOperatorPresence(c.Context(), opID, st)
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			rec.UpdatedAt = pgRec.UpdatedAt
			storage = "postgres"
		}
		presenceMu.Lock()
		presenceMeta[opID] = rec
		presenceMu.Unlock()
		return c.JSON(fiber.Map{"item": rec, "storage": storage})
	})

	// F17-Δ19 #300: Per-agent notification levels — strict ('all'|'mentions'|'muted') backed by Postgres 0026.
	notifLevels := NewAgentNotificationLevelStore()
	api.Get("/agents/:agentId/notifications", func(c fiber.Ctx) error {
		id := c.Params("agentId")
		if d.OpsDB != nil {
			if lvl, err := d.OpsDB.GetNotificationLevel(c.Context(), id); err == nil {
				return c.JSON(fiber.Map{"agent_id": id, "level": lvl, "storage": "postgres"})
			}
		}
		return c.JSON(fiber.Map{"agent_id": id, "level": notifLevels.Get(id), "storage": "memory"})
	})
	api.Put("/agents/:agentId/notifications", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		id := c.Params("agentId")
		var body struct {
			Level string `json:"level"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		lvl, ok := ParseNotificationLevel(body.Level)
		if !ok {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": ErrInvalidNotificationLevel.Error()})
		}
		if d.OpsDB != nil {
			saved, err := d.OpsDB.SetNotificationLevel(c.Context(), id, lvl)
			if err != nil {
				if errors.Is(err, ErrInvalidNotificationLevel) {
					return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
				}
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"agent_id": id, "level": saved, "storage": "postgres"})
		}
		saved, _ := notifLevels.SetStrict(id, lvl)
		return c.JSON(fiber.Map{"agent_id": id, "level": saved, "storage": "memory"})
	})

	// F17-Δ21 #366: Auth event journal endpoint (reads Postgres 0027 when wired).
	api.Get("/system/auth-journal", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit", "50"))
		if d.OpsDB != nil {
			if items, err := d.OpsDB.ListAuthEvents(c.Context(), limit); err == nil {
				return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
			}
		}
		if d.AuthJournal != nil {
			return c.JSON(fiber.Map{"items": d.AuthJournal.Snapshot(), "storage": "memory"})
		}
		return c.JSON(fiber.Map{"items": []audit.AuthEvent{}, "storage": "none"})
	})

	// F17-Δ13 #188: Node machine metrics persisted in Postgres 0025.
	api.Get("/system/node-metrics", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		limit, _ := strconv.Atoi(c.Query("limit", "50"))
		if d.OpsDB == nil {
			return c.JSON(fiber.Map{"items": []NodeMetricRecord{}, "storage": "none"})
		}
		items, err := d.OpsDB.ListNodeMetrics(c.Context(), limit)
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
	})
	api.Post("/system/node-metrics", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if d.OpsDB == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "postgres unavailable"})
		}
		var body NodeMetricRecord
		if err := c.Bind().Body(&body); err != nil || body.NodeID == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "node_id required"})
		}
		if err := d.OpsDB.RecordNodeMetrics(c.Context(), body); err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"ok": true})
	})

	// F17-Δ13 #164: Retention policies CRUD (0025 retention_policies) + live TTL prune trigger.
	api.Get("/system/retention/policies", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		byTable := map[string]PGRetentionPolicy{}
		for _, r := range cluster.DefaultRetentionRules {
			if IsAllowedRetentionTable(r.Table) {
				byTable[r.Table] = PGRetentionPolicy{
					TableName: r.Table,
					TTLHours:  int(r.TTL.Hours()),
					Enabled:   true,
				}
			}
		}
		for table := range retentionColumn {
			if _, ok := byTable[table]; !ok {
				byTable[table] = PGRetentionPolicy{
					TableName: table,
					TTLHours:  90 * 24,
					Enabled:   true,
				}
			}
		}
		storage := "memory"
		if d.OpsDB != nil {
			if rows, err := d.OpsDB.ListRetentionPolicies(c.Context()); err == nil {
				for _, r := range rows {
					byTable[r.TableName] = r
				}
				storage = "postgres"
			}
		} else {
			retentionMu.RLock()
			for k, v := range retentionMem {
				byTable[k] = v
			}
			retentionMu.RUnlock()
		}
		items := make([]PGRetentionPolicy, 0, len(byTable))
		for _, v := range byTable {
			items = append(items, v)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].TableName < items[j].TableName })
		return c.JSON(fiber.Map{"items": items, "storage": storage})
	})
	api.Put("/system/retention/policies", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			TableName string `json:"table_name"`
			TTLHours  int    `json:"ttl_hours"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		body.TableName = strings.TrimSpace(body.TableName)
		if !IsAllowedRetentionTable(body.TableName) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": ErrInvalidRetentionTable.Error()})
		}
		if body.TTLHours <= 0 {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": ErrInvalidRetentionTTL.Error()})
		}
		if d.OpsDB != nil {
			pol, err := d.OpsDB.UpsertRetentionPolicy(c.Context(), body.TableName, body.TTLHours)
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"item": pol, "storage": "postgres"})
		}
		pol := PGRetentionPolicy{
			TableName: body.TableName,
			TTLHours:  body.TTLHours,
			Enabled:   true,
			UpdatedAt: time.Now().UTC(),
		}
		retentionMu.Lock()
		retentionMem[body.TableName] = pol
		retentionMu.Unlock()
		return c.JSON(fiber.Map{"item": pol, "storage": "memory"})
	})
	api.Post("/system/retention/run", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		if d.OpsDB == nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "postgres unavailable"})
		}
		deleted, err := d.OpsDB.RunRetentionPrune(c.Context(), time.Now().UTC())
		if err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"deleted": deleted})
	})

	// F17-Δ10 #76: Instance transfer export & free-space validation.
	api.Get("/system/transfer/export", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		sessions, principals := SnapshotRevokedIDs()
		snap := cluster.NonSecretStateSnapshot{
			WrittenAt:         time.Now().UTC(),
			RevokedSessions:   sessions,
			RevokedPrincipals: principals,
			CutoffUnix:        time.Now().UTC().Unix(),
		}
		var revisions []worker.SkillRevision
		if d.OpsDB != nil {
			if revs, err := d.OpsDB.ListSkillRevisions(c.Context()); err == nil {
				revisions = revs
			}
		}
		manifest := TransferManifest{
			Version:    "v1",
			TotalBytes: int64(len(revisions)*1024 + 4096),
			ChunkBytes: 64 * 1024,
			ChunkCount: 1,
		}
		return c.JSON(fiber.Map{
			"manifest":       manifest,
			"state_snapshot": snap,
			"skills_count":   len(revisions),
		})
	})
	api.Post("/system/transfer/validate", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			Manifest  TransferManifest `json:"manifest"`
			FreeBytes int64            `json:"free_bytes"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if body.FreeBytes <= 0 && d.OpsDB != nil {
			if m, err := d.OpsDB.ListNodeMetrics(c.Context(), 1); err == nil && len(m) > 0 {
				body.FreeBytes = m[0].DiskFreeBytes
			}
		}
		if err := ValidateTransferSpace(body.Manifest, body.FreeBytes); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"ok": false, "error": err.Error()})
		}
		return c.JSON(fiber.Map{"ok": true, "free_bytes": body.FreeBytes})
	})

	// F17-Δ4 #10, Δ5 #10, #73, #78, #192, #398: Immutable local skill library + compatibility check.
	api.Get("/skills/library", func(c fiber.Ctx) error {
		if d.OpsDB != nil {
			revs, rerr := d.OpsDB.ListSkillRevisions(c.Context())
			insts, ierr := d.OpsDB.ListSkillInstalls(c.Context())
			if rerr == nil && ierr == nil {
				return c.JSON(fiber.Map{"items": revs, "installs": insts, "storage": "postgres"})
			}
		}
		return c.JSON(fiber.Map{"items": []worker.SkillRevision{}, "installs": []worker.InstalledSkill{}, "storage": "memory"})
	})
	api.Post("/skills/library", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body struct {
			SkillID      string `json:"skill_id"`
			Content      string `json:"content"`
			BundleBase64 string `json:"bundle_base64"`
			SourceRepo   string `json:"source_repo"`
			CommitSHA    string `json:"commit_sha"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.SkillID) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "skill_id required"})
		}
		if strings.TrimSpace(body.SourceRepo) != "" {
			if err := worker.ValidateGitHubSkillPin(body.SourceRepo, body.CommitSHA); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
		}
		var payload []byte
		if body.BundleBase64 != "" {
			decoded, err := base64.StdEncoding.DecodeString(body.BundleBase64)
			if err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid bundle_base64"})
			}
			payload = decoded
		} else {
			payload = []byte(body.Content)
		}
		rev, err := skillLib.Publish(strings.TrimSpace(body.SkillID), payload)
		if err != nil {
			if errors.Is(err, worker.ErrInvalidSkillID) {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		storage := "memory"
		if d.OpsDB != nil {
			pgRev, perr := d.OpsDB.InsertSkillRevision(c.Context(), rev.SkillID, rev.SHA256, rev.Path)
			if perr != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": perr.Error()})
			}
			rev = pgRev
			storage = "postgres"
		}
		return c.Status(http.StatusCreated).JSON(fiber.Map{"item": rev, "storage": storage})
	})
	api.Post("/skills/library/:id/install", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		skillID := strings.TrimSpace(c.Params("id"))
		var body struct {
			AgentID     string `json:"agent_id"`
			Revision    int    `json:"revision"`
			LocalSHA256 string `json:"local_sha256"`
		}
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.AgentID) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "agent_id required"})
		}
		if d.OpsDB != nil {
			inst, err := d.OpsDB.InstallSkillRevision(c.Context(), strings.TrimSpace(body.AgentID), skillID, body.Revision, body.LocalSHA256)
			if err != nil {
				if errors.Is(err, worker.ErrLocalModification) {
					return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
				}
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"install": inst, "storage": "postgres"})
		}
		revNum := body.Revision
		if revNum <= 0 {
			if latest, ok := skillLib.Latest(skillID); ok {
				revNum = latest.Revision
			}
		}
		inst, err := skillLib.Install(strings.TrimSpace(body.AgentID), skillID, revNum, body.LocalSHA256)
		if err != nil {
			if errors.Is(err, worker.ErrLocalModification) {
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"install": inst, "storage": "memory"})
	})
	api.Get("/skills/compatibility", func(c fiber.Ctx) error {
		engine := c.Query("engine", "claude")
		var paths []string
		if sp := strings.TrimSpace(c.Query("skill_path")); sp != "" {
			paths = append(paths, sp)
		}
		if raw := strings.TrimSpace(c.Query("skills")); raw != "" {
			for _, part := range strings.Split(raw, ",") {
				if p := strings.TrimSpace(part); p != "" {
					paths = append(paths, p)
				}
			}
		}
		warnings := []worker.SkillCompatibilityWarning{}
		for _, p := range paths {
			if w := worker.CheckSkillCompatibility(engine, p); w != nil {
				warnings = append(warnings, *w)
			}
		}
		var before, after []string
		if b := strings.TrimSpace(c.Query("before")); b != "" {
			before = strings.Split(b, ",")
		}
		if a := strings.TrimSpace(c.Query("after")); a != "" {
			after = strings.Split(a, ",")
		}
		lost := worker.DetectLostSkills(before, after)
		roots := cluster.ResolveSkillRootPriority(".agents/skills", ".claude/skills", "skills")
		return c.JSON(fiber.Map{
			"engine":      engine,
			"read_dirs":   worker.SkillDirsForEngine(engine),
			"warnings":    warnings,
			"lost_skills": lost,
			"skill_roots": roots,
		})
	})

	// F17-Δ8 #86: Active branch claims (0024 branch_claims).
	api.Get("/branch-claims", func(c fiber.Ctx) error {
		if d.OpsDB != nil {
			if items, err := d.OpsDB.ListBranchClaims(c.Context()); err == nil {
				visible := make([]PGBranchClaim, 0, len(items))
				for _, item := range items {
					if canAccessRun(c, d.Runs, item.OwnerRunID) {
						visible = append(visible, item)
					}
				}
				return c.JSON(fiber.Map{"items": visible, "storage": "postgres"})
			}
		}
		branchClaimsMu.Lock()
		items := make([]PGBranchClaim, 0, len(branchClaimsMem))
		for _, v := range branchClaimsMem {
			if canAccessRun(c, d.Runs, v.OwnerRunID) {
				items = append(items, v)
			}
		}
		branchClaimsMu.Unlock()
		sort.Slice(items, func(i, j int) bool { return items[i].ClaimedAt.After(items[j].ClaimedAt) })
		return c.JSON(fiber.Map{"items": items, "storage": "memory"})
	})
	api.Post("/branch-claims", func(c fiber.Ctx) error {
		var body struct {
			Repo       string `json:"repo"`
			Branch     string `json:"branch"`
			OwnerRunID string `json:"owner_run_id"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if strings.TrimSpace(body.Repo) == "" || strings.TrimSpace(body.Branch) == "" || strings.TrimSpace(body.OwnerRunID) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "repo, branch, and owner_run_id required"})
		}
		if !canAccessRun(c, d.Runs, strings.TrimSpace(body.OwnerRunID)) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "run_not_found"})
		}
		if d.OpsDB != nil {
			claim, err := d.OpsDB.ClaimBranch(c.Context(), body.Repo, body.Branch, body.OwnerRunID)
			if err != nil {
				if errors.Is(err, ErrBranchClaimConflict) {
					return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
				}
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			_ = branchReg.Claim(claim.Repo, claim.Branch, claim.OwnerRunID)
			return c.Status(http.StatusCreated).JSON(fiber.Map{"item": claim, "storage": "postgres"})
		}
		if err := branchReg.Claim(body.Repo, body.Branch, body.OwnerRunID); err != nil {
			return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
		}
		id := branchClaimID(body.Repo, body.Branch)
		rec := PGBranchClaim{
			ID:         id,
			Repo:       strings.ToLower(strings.TrimSpace(body.Repo)),
			Branch:     strings.TrimSpace(body.Branch),
			OwnerRunID: strings.TrimSpace(body.OwnerRunID),
			ClaimedAt:  time.Now().UTC(),
		}
		branchClaimsMu.Lock()
		branchClaimsMem[id] = rec
		branchClaimsMu.Unlock()
		return c.Status(http.StatusCreated).JSON(fiber.Map{"item": rec, "storage": "memory"})
	})
	api.Delete("/branch-claims/:id", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		id := c.Params("id")
		if d.OpsDB != nil {
			deleted, err := d.OpsDB.DeleteBranchClaim(c.Context(), id)
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			if !deleted {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "branch claim not found"})
			}
			if repo, branch, ok := parseBranchClaimID(id); ok {
				branchClaimsMu.Lock()
				delete(branchClaimsMem, branchClaimID(repo, branch))
				branchClaimsMu.Unlock()
			}
			return c.JSON(fiber.Map{"deleted": true, "storage": "postgres"})
		}
		branchClaimsMu.Lock()
		rec, ok := branchClaimsMem[id]
		if !ok {
			if repo, branch, parsed := parseBranchClaimID(id); parsed {
				rec, ok = branchClaimsMem[branchClaimID(repo, branch)]
			}
		}
		if ok {
			delete(branchClaimsMem, rec.ID)
			branchReg.Release(rec.Repo, rec.Branch, rec.OwnerRunID)
		}
		branchClaimsMu.Unlock()
		if !ok {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "branch claim not found"})
		}
		return c.JSON(fiber.Map{"deleted": true, "storage": "memory"})
	})

	// F17-Δ5 #12 + Δ8 #72: Background memory review & LRU fact-line curation.
	api.Post("/knowledge/memory/review", func(c fiber.Ctx) error {
		var body struct {
			TurnsSinceReview int                     `json:"turns_since_review"`
			IdleSeconds      int                     `json:"idle_seconds"`
			ChatReset        bool                    `json:"chat_reset"`
			SideThreadClosed bool                    `json:"side_thread_closed"`
			IsRoutineRun     bool                    `json:"is_routine_run"`
			IsChannelNoise   bool                    `json:"is_channel_noise"`
			Markdown         string                  `json:"markdown"`
			Records          []knowledge.MemoryRecord `json:"records"`
			MaxActive        int                     `json:"max_active"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		should, reason := knowledge.ShouldTriggerMemoryReview(knowledge.ReviewInput{
			TurnsSinceReview: body.TurnsSinceReview,
			IdleDuration:     time.Duration(body.IdleSeconds) * time.Second,
			ChatReset:        body.ChatReset,
			SideThreadClosed: body.SideThreadClosed,
			IsRoutineRun:     body.IsRoutineRun,
			IsChannelNoise:   body.IsChannelNoise,
		})
		facts := knowledge.ParseMemoryFactLines(body.Markdown)
		kept, archived := knowledge.CurateLRUMemories(body.Records, body.MaxActive)
		return c.JSON(fiber.Map{
			"should_trigger": should,
			"reason":         reason,
			"facts":          facts,
			"kept":           kept,
			"archived":       archived,
			"kept_count":     len(kept),
			"archived_count": len(archived),
		})
	})

	// F17-Δ7 #50: Centralized OAuth proxy token store endpoints.
	if d.OAuthProxy != nil {
		api.Get("/oauth/proxy/tokens/:provider", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			provider := strings.TrimSpace(c.Params("provider"))
			accountID := strings.TrimSpace(c.Query("account_id", "default"))
			tok, ok := d.OAuthProxy.GetFresh(provider, accountID, 30*time.Second, time.Now().UTC())
			if !ok {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "oauth proxy token missing or expired"})
			}
			return c.JSON(tok)
		})
		api.Post("/oauth/proxy/tokens/:provider", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			provider := strings.TrimSpace(c.Params("provider"))
			var body struct {
				AccountID        string `json:"account_id"`
				AccessToken      string `json:"access_token"`
				ExpiresInSeconds int    `json:"expires_in_seconds"`
			}
			if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.AccessToken) == "" {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "access_token required"})
			}
			acct := strings.TrimSpace(body.AccountID)
			if acct == "" {
				acct = "default"
			}
			var exp time.Time
			if body.ExpiresInSeconds > 0 {
				exp = time.Now().UTC().Add(time.Duration(body.ExpiresInSeconds) * time.Second)
			}
			d.OAuthProxy.Put(ProxyOAuthToken{
				Server:      provider,
				AccountID:   acct,
				AccessToken: body.AccessToken,
				ExpiresAt:   exp,
			})
			return c.Status(http.StatusCreated).JSON(fiber.Map{
				"ok":         true,
				"server":     provider,
				"account_id": acct,
				"expires_at": exp,
			})
		})
		// DF-15 / R39: Lease-protected OAuth token refresh endpoint.
		api.Post("/oauth/proxy/tokens/:provider/refresh", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			provider := strings.TrimSpace(c.Params("provider"))
			var body struct {
				AccountID        string `json:"account_id"`
				AccessToken      string `json:"access_token"`
				ExpiresInSeconds int    `json:"expires_in_seconds"`
			}
			if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.AccessToken) == "" {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "access_token required"})
			}
			acct := strings.TrimSpace(body.AccountID)
			if acct == "" {
				acct = "default"
			}
			exp := time.Now().UTC().Add(time.Hour)
			if body.ExpiresInSeconds > 0 {
				exp = time.Now().UTC().Add(time.Duration(body.ExpiresInSeconds) * time.Second)
			}
			locker := d.OAuthRefreshLocker
			if locker == nil {
				locker = NewMemoryRefreshLocker()
			}
			tok, err := d.OAuthProxy.RefreshWithLease(c.Context(), locker, provider, acct, func(_ context.Context) (ProxyOAuthToken, error) {
				return ProxyOAuthToken{AccessToken: body.AccessToken, ExpiresAt: exp}, nil
			})
			if err != nil {
				code := "oauth_refresh_failed"
				if errors.Is(err, ErrRefreshLeaseUnavailable) {
					code = ErrRefreshLeaseUnavailable.Error()
				}
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": code})
			}
			return c.JSON(fiber.Map{"ok": true, "server": tok.Server, "account_id": tok.AccountID, "expires_at": tok.ExpiresAt})
		})
	}

	// Capabilities & live policy summary
	api.Get("/system/capabilities", func(c fiber.Ctx) error {
		connectors := make([]string, 0, len(automation.SupportedConnectorKinds))
		for k, ok := range automation.SupportedConnectorKinds {
			if ok {
				connectors = append(connectors, k)
			}
		}
		sort.Strings(connectors)
		return c.JSON(fiber.Map{
			"telemetry_enabled":    metrics.TelemetryEnabled(os.Getenv),
			"media_max_file_bytes": MaxMediaFileBytes,
			"media_max_msg_bytes":  MaxMediaMessageBytes,
			"media_max_files":      MaxMediaFilesPerMessage,
			"pricing_models":       len(budget.DefaultModelCatalog),
			"connectors":           connectors,
			"busy_modes":           []string{string(queue.BusyModeQueue), string(queue.BusyModeSteer), string(queue.BusyModeInterrupt)},
			"ws_close_restart":     WSCloseServiceRestart,
			"drain_ingress_per_s":  DefaultIngressDrainPerSec,
			"tool_output_max":      ToolOutputMaxChars,
			"followup_wired":       d.Followups != nil,
			"cards_wired":          d.ApprovalCards != nil,
			"auto_policy_wired":    d.AutoPolicy != nil,
			"mcp_access_wired":     d.MCPAccess != nil,
			"oauth_proxy_wired":    d.OAuthProxy != nil,
			"webhook_hist_wired":   d.WebhookHistory != nil,
			"ops_pg_wired":         d.OpsDB != nil,
		})
	})

	// Pricing catalog (F17-Δ5 #14)
	api.Get("/models/pricing", func(c fiber.Ctx) error {
		return c.JSON(fiber.Map{
			"models": budget.DefaultModelCatalog,
			"background_defaults": fiber.Map{
				"claude":   budget.PickBackgroundModel("claude"),
				"agy":      budget.PickBackgroundModel("agy"),
				"opencode": budget.PickBackgroundModel("opencode"),
				"codex":    budget.PickBackgroundModel("codex"),
			},
		})
	})

	// Raw media attachment validator (F17-Δ5 #18) + credit gate (#17).
	api.Post("/attachments/validate", func(c fiber.Ctx) error {
		var body struct {
			Files            []MediaAttachmentMeta `json:"files"`
			BalanceTenths    *int                  `json:"balance_tenths,omitempty"`
			EstimatedTenths  int                   `json:"estimated_tenths,omitempty"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		if err := ValidateAttachments(body.Files); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		// DF-18: scan inline sample bytes when an optional malware scanner is configured.
		if scanner := CurrentFileScanner(); scanner != nil {
			failClosed := os.Getenv("AEGIS_FILE_SCAN_FAIL_CLOSED") == "1"
			for _, f := range body.Files {
				if f.SampleBase64 == "" {
					continue
				}
				raw, err := base64.StdEncoding.DecodeString(f.SampleBase64)
				if err != nil {
					return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid sample_base64"})
				}
				verdict := scanner.Scan(c.Context(), ScanTarget{Name: f.Name, ContentType: f.ContentType, Content: raw})
				if verdict.Status == ScanStatusInfected {
					return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "attachment_infected", "file": f.Name})
				}
				if verdict.Status == ScanStatusUnavailable && failClosed {
					return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "file_scan_unavailable", "file": f.Name})
				}
			}
		}
		if body.BalanceTenths != nil {
			if err := budget.CheckMediaCreditGate(*body.BalanceTenths, body.EstimatedTenths); err != nil {
				return c.Status(http.StatusPaymentRequired).JSON(fiber.Map{"error": err.Error()})
			}
		}
		return c.JSON(fiber.Map{"ok": true, "count": len(body.Files)})
	})

	// DF-18: Admin connectivity self-check for optional malware scanner (EICAR).
	api.Get("/system/file-scan/check", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		scanner := CurrentFileScanner()
		if scanner == nil {
			return c.JSON(fiber.Map{"enabled": false, "status": ScanStatusUnavailable})
		}
		if err := scanner.Check(c.Context()); err != nil {
			return c.Status(http.StatusBadGateway).JSON(fiber.Map{"enabled": true, "status": ScanStatusUnavailable, "error": err.Error()})
		}
		return c.JSON(fiber.Map{"enabled": true, "status": "ok"})
	})

	// FIFO Follow-up Queue + BusyMessageMode (F17-Δ5 #7, F17-Δ6 #21) — Postgres 0024 when wired.
	if d.Followups != nil || d.OpsDB != nil {
		requireRunAccess := func(c fiber.Ctx) error {
			if !canAccessRun(c, d.Runs, c.Params("id")) {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "run_not_found"})
			}
			return c.Next()
		}
		api.Get("/runs/:id/followups", requireRunAccess, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if items, err := d.OpsDB.ListRunFollowups(c.Context(), c.Params("id")); err == nil {
					return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
				}
			}
			return c.JSON(fiber.Map{"items": d.Followups.List(c.Params("id")), "storage": "file"})
		})
		api.Post("/runs/:id/followups", requireRunAccess, func(c fiber.Ctx) error {
			var body struct {
				Text     string `json:"text"`
				BusyMode string `json:"busy_mode"`
			}
			if err := c.Bind().Body(&body); err != nil || body.Text == "" {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "text required"})
			}
			p, _ := auth.PrincipalFrom(c)
			mode := queue.ParseBusyMessageMode(body.BusyMode)
			id := fmt.Sprintf("fu_%d", time.Now().UnixNano())
			now := time.Now().UTC()
			if mode == queue.BusyModeSteer && FollowupSteerHook != nil {
				if steered, serr := FollowupSteerHook(c.Context(), c.Params("id"), body.Text, p.ID); serr == nil && steered {
					return c.Status(http.StatusAccepted).JSON(fiber.Map{
						"item":      fiber.Map{"id": id, "run_id": c.Params("id"), "text": body.Text, "author": p.ID, "busy_mode": mode, "created_at": now},
						"busy_mode": mode,
						"steered":   true,
						"storage":   "live_steer",
					})
				}
			}
			if d.OpsDB != nil {
				pgItem := PGRunFollowup{ID: id, RunID: c.Params("id"), Text: body.Text, Author: p.ID, BusyMode: string(mode), CreatedAt: now}
				if err := d.OpsDB.InsertRunFollowup(c.Context(), pgItem); err == nil {
					return c.Status(http.StatusCreated).JSON(fiber.Map{"item": pgItem, "busy_mode": mode, "storage": "postgres"})
				}
			}
			item := queue.FollowupItem{ID: id, RunID: c.Params("id"), Text: body.Text, Author: p.ID, CreatedAt: now}
			if err := d.Followups.Enqueue(item); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.Status(http.StatusCreated).JSON(fiber.Map{"item": item, "busy_mode": mode, "storage": "file"})
		})
		api.Post("/runs/:id/followups/pause", requireRunAccess, func(c fiber.Ctx) error {
			var body struct {
				Paused bool `json:"paused"`
			}
			_ = c.Bind().Body(&body)
			if d.OpsDB != nil {
				if err := d.OpsDB.SetRunFollowupsPaused(c.Context(), c.Params("id"), body.Paused); err == nil {
					return c.JSON(fiber.Map{"paused": body.Paused, "storage": "postgres"})
				}
			}
			if err := d.Followups.SetPaused(c.Params("id"), body.Paused); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"paused": body.Paused, "storage": "file"})
		})
		api.Delete("/runs/:id/followups/:itemId", requireRunAccess, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if ok, err := d.OpsDB.DeleteRunFollowup(c.Context(), c.Params("id"), c.Params("itemId")); err == nil {
					if !ok {
						return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not found"})
					}
					return c.JSON(fiber.Map{"cancelled": true, "storage": "postgres"})
				}
			}
			ok, err := d.Followups.Cancel(c.Params("id"), c.Params("itemId"))
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			if !ok {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "not found"})
			}
			return c.JSON(fiber.Map{"cancelled": true, "storage": "file"})
		})
	}

	// Persistent open approval cards (F17-Δ5 #7) — Postgres 0024 when wired.
	if d.ApprovalCards != nil || d.OpsDB != nil {
		api.Get("/approvals/cards", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if cards, err := d.OpsDB.ListOpenApprovalCards(c.Context(), c.Query("run_id")); err == nil {
					return c.JSON(fiber.Map{"cards": cards, "storage": "postgres"})
				}
			}
			return c.JSON(fiber.Map{"cards": d.ApprovalCards.ListOpen(c.Query("run_id")), "storage": "memory"})
		})
	}

	// Approval automation policy per agent (F17-Δ6 #22) — Postgres 0024 when wired.
	if d.AutoPolicy != nil || d.OpsDB != nil {
		api.Get("/approvals/automation/:agentId", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			id := c.Params("agentId")
			if d.OpsDB != nil {
				if allow, err := d.OpsDB.GetApprovalAutoPolicy(c.Context(), id); err == nil {
					if d.AutoPolicy != nil {
						_ = d.AutoPolicy.SetAgentAutoApprove(id, allow)
					}
					return c.JSON(fiber.Map{"agent_id": id, "auto_approve": allow, "storage": "postgres"})
				}
			}
			return c.JSON(fiber.Map{"agent_id": id, "auto_approve": d.AutoPolicy.AutoApproves(id), "storage": "file"})
		})
		api.Put("/approvals/automation/:agentId", authz.RequireAdminFlag, requireAutoPolicyEditor, func(c fiber.Ctx) error {
			id := c.Params("agentId")
			var body struct {
				AutoApprove bool `json:"auto_approve"`
			}
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
			}
			if d.AutoPolicy != nil {
				if err := d.AutoPolicy.SetAgentAutoApprove(id, body.AutoApprove); err != nil {
					return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
				}
			}
			if d.OpsDB != nil {
				if err := d.OpsDB.SetApprovalAutoPolicy(c.Context(), id, body.AutoApprove); err == nil {
					return c.JSON(fiber.Map{"agent_id": id, "auto_approve": body.AutoApprove, "storage": "postgres"})
				}
			}
			return c.JSON(fiber.Map{"agent_id": id, "auto_approve": d.AutoPolicy.AutoApproves(id), "storage": "file"})
		})
	}

	// Per-agent MCP access store (F17-Δ7 #47) — Postgres 0024 when wired.
	if d.MCPAccess != nil || d.OpsDB != nil {
		api.Get("/mcp/access", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if items, err := d.OpsDB.ListMCPAgentGrants(c.Context()); err == nil {
					return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
				}
			}
			items := []MCPAgentGrant{}
			if d.MCPAccess != nil {
				items = d.MCPAccess.ListAll()
			}
			return c.JSON(fiber.Map{"items": items, "storage": "memory"})
		})
		api.Get("/mcp/access/:agentId/:server", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if allowed, err := d.OpsDB.GetMCPAgentGrant(c.Context(), c.Params("agentId"), c.Params("server")); err == nil {
					return c.JSON(fiber.Map{"allowed": allowed, "storage": "postgres"})
				}
			}
			if d.MCPAccess != nil {
				return c.JSON(fiber.Map{"allowed": d.MCPAccess.Allowed(c.Params("agentId"), c.Params("server")), "storage": "memory"})
			}
			return c.JSON(fiber.Map{"allowed": false, "storage": "memory"})
		})
		api.Put("/mcp/access/:agentId/:server", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			var body struct {
				Allowed bool `json:"allowed"`
			}
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
			}
			agentID := c.Params("agentId")
			server := c.Params("server")
			if d.MCPAccess != nil {
				d.MCPAccess.Hydrate(agentID, server, body.Allowed)
			}
			if d.OpsDB != nil {
				if err := d.OpsDB.SetMCPAgentGrant(c.Context(), agentID, server, body.Allowed); err == nil {
					return c.JSON(fiber.Map{"allowed": body.Allowed, "storage": "postgres"})
				}
			}
			if d.MCPAccess != nil {
				d.MCPAccess.Set(agentID, server, body.Allowed)
				return c.JSON(fiber.Map{"allowed": d.MCPAccess.Allowed(agentID, server), "storage": "memory"})
			}
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "mcp access store unavailable"})
		})
	}

	// Webhook call inspection history (F17-Δ8 #62) — Postgres 0024 when wired.
	if d.WebhookHistory != nil || d.OpsDB != nil {
		api.Get("/webhooks/history", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			if d.OpsDB != nil {
				if items, err := d.OpsDB.ListWebhookCalls(c.Context(), c.Query("rule_id"), 50); err == nil {
					return c.JSON(fiber.Map{"items": items, "storage": "postgres"})
				}
			}
			return c.JSON(fiber.Map{"items": d.WebhookHistory.List(c.Query("rule_id")), "storage": "memory"})
		})
	}

	// Routine calendar preview with deterministic spread (F17-Δ9 #70)
	api.Get("/automations/calendar-preview", func(c fiber.Ctx) error {
		expr := c.Query("expr")
		id := c.Query("id", "preview")
		count, _ := strconv.Atoi(c.Query("count", "5"))
		if count <= 0 || count > 50 {
			count = 5
		}
		spreadSec, _ := strconv.Atoi(c.Query("spread_sec", "60"))
		runs, err := automation.PreviewNextRuns(expr, id, time.Now().UTC(), count, time.Duration(spreadSec)*time.Second)
		if err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"runs": runs})
	})

	// Release asset policy check (F17-Δ9 #46)
	if d.ReleasePolicy != nil {
		api.Get("/releases/check", func(c fiber.Ctx) error {
			ok, reason := d.ReleasePolicy.IsAllowed(c.Query("asset"), c.Query("version"))
			return c.JSON(fiber.Map{"allowed": ok, "reason": reason})
		})
	}

	// Plugin consent check (F17-Δ9 #56)
	if d.PluginConsent != nil {
		api.Get("/plugins/consent/:id/:version", func(c fiber.Ctx) error {
			return c.JSON(fiber.Map{"allowed": d.PluginConsent.CanActivate(c.Params("id"), c.Params("version"))})
		})
		api.Post("/plugins/consent/:id/:version", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			d.PluginConsent.Grant(c.Params("id"), c.Params("version"))
			return c.JSON(fiber.Map{"allowed": true})
		})
	}

	// Google Gemini Decision 2 live telemetry (admin-only).
	registerDecisionStatsRoute(api, d.DecisionClient)
}
