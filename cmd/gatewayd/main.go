// Package main is the AEGIS Gateway binary entrypoint (per F2 plan Task 1 Step 5).
// This thin wrapper exists because cmd/gateway/ is package gateway (required for
// testability) and Go forbids importing package main across compilation units.
//
// F3 adds mTLS wiring: when AEGIS_TLS_CERT_FILE and AEGIS_TLS_KEY_FILE are set,
// the gateway serves HTTPS with a tls.CertLoader-backed GetCertificate callback
// (periodic refresh via internal/tls). When unset, the gateway falls back to
// plain HTTP (dev mode).
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/tls"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/pgpoolcfg"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	tlspkg "github.com/aegis/aegis/internal/tls"
	"github.com/gofiber/fiber/v3"
	"github.com/hibiken/asynq"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/nats-io/nats.go"
)

// approvalStoreWithPending is what the gateway needs from an approval store:
// the router.ApprovalStore surface plus the pending scan the escalation worker
// drives. Both the Postgres store and the dev no-op satisfy it.
type approvalStoreWithPending interface {
	router.ApprovalStore
	PendingIDs(ctx context.Context) ([]string, error)
}

// approvalStoreAdapter is the no-op ApprovalStore used by F5 so the F5 deps
// (idempotency / notifier / routing / webhook receiver) can be wired into
// the gateway without requiring the F5.1 PostgreSQL-backed store. It satisfies
// router.ApprovalStore via Create/Get/List.
type approvalStoreAdapter struct{}

func (approvalStoreAdapter) Create(_ context.Context, _ capability.Approval) error { return nil }
func (approvalStoreAdapter) Get(_ context.Context, id string) (capability.Approval, error) {
	return capability.Approval{}, fiber.NewError(404, "approval "+id+" not found (F5 stub; F5.1 wires PostgreSQL store)")
}
func (approvalStoreAdapter) List(_ context.Context, _ capability.ApprovalState, _ string) ([]capability.Approval, error) {
	return nil, nil
}

// Update (P1-C4): no-op stub. The decision endpoint now calls Update
// after every Approve/Deny so the state transition is durably
// persisted. F5.1 will swap this for a real Postgres-backed impl.
func (approvalStoreAdapter) Update(_ context.Context, _ capability.Approval) error { return nil }

// PendingIDs (P1-F5) lets the EscalationWorker scan pending approvals.
// The F5 stub returns no pending IDs — meaning the F5 escalation
// chain has nothing to operate on in dev. F5.1+ will swap for a
// real Postgres-backed impl that lists pending rows.
func (approvalStoreAdapter) PendingIDs(_ context.Context) ([]string, error) {
	return nil, nil
}

// cardHookedApprovalStore ensures every approval persisted through
// ApprovalStore.Create / Update (including F16 factory.gate and F20
// factory.improvement, not only HTTP/policy-gate/ACP paths) updates
// approval_cards via router.ApprovalCardHook.
type cardHookedApprovalStore struct {
	approvalStoreWithPending
}

func (s *cardHookedApprovalStore) Create(ctx context.Context, a capability.Approval) error {
	if err := s.approvalStoreWithPending.Create(ctx, a); err != nil {
		return err
	}
	metrics.Default.IncApprovalRequest()
	if router.ApprovalCardHook != nil {
		state := "open"
		if a.State == capability.ApprovalExpired {
			state = "expired"
		} else if a.State.Terminal() {
			state = "resolved"
		}
		router.ApprovalCardHook(ctx, a, state)
	}
	return nil
}

func (s *cardHookedApprovalStore) Update(ctx context.Context, a capability.Approval) error {
	if err := s.approvalStoreWithPending.Update(ctx, a); err != nil {
		return err
	}
	s.notifyTerminal(ctx, a)
	return nil
}

func (s *cardHookedApprovalStore) UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error {
	if uh, ok := s.approvalStoreWithPending.(interface {
		UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error
	}); ok {
		if err := uh.UpdateWithHook(ctx, a, hook); err != nil {
			return err
		}
		s.notifyTerminal(ctx, a)
		return nil
	}
	if err := s.approvalStoreWithPending.Update(ctx, a); err != nil {
		return err
	}
	if hook != nil {
		if err := hook(ctx); err != nil {
			return err
		}
	}
	s.notifyTerminal(ctx, a)
	return nil
}

func (s *cardHookedApprovalStore) notifyTerminal(ctx context.Context, a capability.Approval) {
	if router.ApprovalCardHook != nil && a.State.Terminal() {
		state := "resolved"
		if a.State == capability.ApprovalExpired {
			state = "expired"
		}
		router.ApprovalCardHook(ctx, a, state)
	}
}

// gateHookedApprovalStore bridges F16's gate hook to the F5 approval broker.
// router.ApprovalDeps does not expose a GateHook field yet, so the hook rides
// the persistence call instead: every successful Update (the human decision
// endpoint and the escalation auto-deny path) fires the hook AFTER the
// approval row is persisted. Errors are logged, never surfaced to the caller:
// the decision is already durable and workitem.Service.Tick reconciles any
// pending gate that the hook missed.
type gateHookedApprovalStore struct {
	approvalStoreWithPending
	hook func(ctx context.Context, a capability.Approval) error
}

func (s *gateHookedApprovalStore) Update(ctx context.Context, a capability.Approval) error {
	if err := s.approvalStoreWithPending.Update(ctx, a); err != nil {
		return err
	}
	s.fireGateHook(ctx, a)
	return nil
}

func (s *gateHookedApprovalStore) UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error {
	if uh, ok := s.approvalStoreWithPending.(interface {
		UpdateWithHook(ctx context.Context, a capability.Approval, hook func(context.Context) error) error
	}); ok {
		if err := uh.UpdateWithHook(ctx, a, hook); err != nil {
			return err
		}
		s.fireGateHook(ctx, a)
		return nil
	}
	if err := s.approvalStoreWithPending.Update(ctx, a); err != nil {
		return err
	}
	if hook != nil {
		if err := hook(ctx); err != nil {
			return err
		}
	}
	s.fireGateHook(ctx, a)
	return nil
}

func (s *gateHookedApprovalStore) fireGateHook(ctx context.Context, a capability.Approval) {
	if s.hook != nil && a.Action == "factory.gate" {
		if err := s.hook(ctx, a); err != nil {
			log.Printf("gatewayd: F16 gate hook for approval %s failed (tick will reconcile): %v", a.ID, err)
		}
	}
}

// sharedSecret reads an env var or returns the dev-mode default. Used for
// the F5 webhook HMAC secret.
func sharedSecret(envKey string) []byte {
	if v := os.Getenv(envKey); v != "" {
		return []byte(v)
	}
	return []byte("dev-only-change-me-32bytes!")
}

// fanOutNotifier fans a Send out across both Email and Webhook channels
// (F5 design D1). Either field may be nil; the non-nil one receives the
// call. Failure of either is logged but neither aborts the other.
type fanOutNotifier struct {
	email, webhook approval.Notifier
}

func newFanOutNotifier(email, webhook approval.Notifier) approval.Notifier {
	return &fanOutNotifier{email: email, webhook: webhook}
}

// levelAwareNotifier gates outbound approval/system notifications through
// agent_notification_levels (0026: 'all'|'mentions'|'muted'), operator presence
// away-state (0027), and NotificationRegistry deduplication (#94, #300, #374).
type levelAwareNotifier struct {
	inner       approval.Notifier
	opsDB       *router.OpsPGStore
	reg         *approval.NotificationRegistry
	getLevel    func(ctx context.Context, agentID string) (string, error)
	getPresence func(ctx context.Context, operatorID string) (string, bool, error)
}

func (n *levelAwareNotifier) Send(ctx context.Context, wsID, event string, body []byte) error {
	if n == nil || n.inner == nil {
		return nil
	}
	var parsed struct {
		ApprovalID string `json:"approval_id"`
		Approver   string `json:"approver"`
		RiskClass  string `json:"risk_class"`
		Emergency  bool   `json:"emergency"`
	}
	_ = json.Unmarshal(body, &parsed)
	targetAgent := parsed.Approver
	if targetAgent == "" {
		targetAgent = wsID
	}
	evLower := strings.ToLower(event)
	levelLookup := n.getLevel
	if levelLookup == nil && n.opsDB != nil {
		levelLookup = n.opsDB.GetNotificationLevel
	}
	if levelLookup != nil && targetAgent != "" {
		if lvl, err := levelLookup(ctx, targetAgent); err == nil {
			switch strings.ToLower(strings.TrimSpace(lvl)) {
			case "muted":
				if !parsed.Emergency && !strings.Contains(evLower, "escalat") {
					return nil
				}
			case "mentions":
				isHighPriority := strings.Contains(evLower, "error") ||
					strings.Contains(evLower, "fail") ||
					strings.Contains(evLower, "deny") ||
					strings.Contains(evLower, "question") ||
					strings.Contains(evLower, "mention") ||
					strings.Contains(evLower, "escalat") ||
					parsed.RiskClass == string(capability.RiskWriteShared) ||
					parsed.RiskClass == string(capability.RiskDestructive) ||
					len(automation.ExtractMentionsOutsideCode(string(body))) > 0
				if !isHighPriority {
					return nil
				}
			}
		}
	}
	userAway := true
	if n.getPresence != nil && targetAgent != "" {
		if st, found, err := n.getPresence(ctx, targetAgent); err == nil && found {
			userAway = st != "online"
		}
	} else if n.opsDB != nil && targetAgent != "" {
		if pres, found, err := n.opsDB.GetOperatorPresence(ctx, targetAgent); err == nil && found {
			userAway = pres.State != "online"
		}
	}
	if n.reg != nil && parsed.ApprovalID != "" {
		if !n.reg.ShouldNotify(event+":"+parsed.ApprovalID, userAway) {
			return nil
		}
	}
	return n.inner.Send(ctx, wsID, event, body)
}

func (c *fanOutNotifier) Send(ctx context.Context, wsID, event string, body []byte) error {
	if c.email != nil {
		if err := c.email.Send(ctx, wsID, event, body); err != nil {
			log.Printf("fan-out-notifier: email: %v", err)
		}
	}
	if c.webhook != nil {
		if err := c.webhook.Send(ctx, wsID, event, body); err != nil {
			log.Printf("fan-out-notifier: webhook: %v", err)
			return err
		}
	}
	return nil
}

func workerPromptMaxTokens() int {
	if v := os.Getenv("AEGIS_FACTORY_PROMPT_MAX_TOKENS"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}
	return 12000
}

// sovereignLocalModels parses the deployment-trusted local model allowlist
// (comma-separated). When set on a sovereign workspace, any resolved model
// outside this list is rejected regardless of definition-declared tier (W15).
func sovereignLocalModels() map[string]bool {
	raw := strings.TrimSpace(os.Getenv("AEGIS_SOVEREIGN_LOCAL_MODELS"))
	if raw == "" {
		return nil
	}
	out := map[string]bool{}
	for _, part := range strings.Split(raw, ",") {
		if m := strings.TrimSpace(part); m != "" {
			out[m] = true
		}
	}
	return out
}

// workloadTokenIssuer builds the W14 short-lived Ed25519 JWT issuer. The key
// must be shared with the external egress broker via AEGIS_WORKLOAD_JWT_KEY
// (hex or base64 of a 32-byte Ed25519 seed or 64-byte private key).
func workloadTokenIssuer(stageTimeout time.Duration) func(string, string, string, string) (string, string, error) {
	var priv ed25519.PrivateKey
	if raw := strings.TrimSpace(os.Getenv("AEGIS_WORKLOAD_JWT_KEY")); raw != "" {
		keyBytes, err := hex.DecodeString(raw)
		if err != nil {
			keyBytes, err = base64.StdEncoding.DecodeString(raw)
		}
		switch len(keyBytes) {
		case ed25519.SeedSize:
			priv = ed25519.NewKeyFromSeed(keyBytes)
		case ed25519.PrivateKeySize:
			priv = ed25519.PrivateKey(keyBytes)
		default:
			log.Printf("gatewayd: WARNING AEGIS_WORKLOAD_JWT_KEY is not a 32/64-byte Ed25519 key; egressBroker workloads will fail closed")
		}
	}
	if priv == nil {
		var err error
		priv, _, err = worker.GenerateWorkloadKey()
		if err != nil {
			log.Printf("gatewayd: WARNING failed to generate ephemeral workload JWT key: %v", err)
			return nil
		}
		log.Printf("gatewayd: WARNING AEGIS_WORKLOAD_JWT_KEY unset - using ephemeral Ed25519 key; configure the same key on the egress broker")
	}
	ttl := stageTimeout + 5*time.Minute
	if ttl > worker.MaxWorkloadTokenTTL || ttl <= 0 {
		ttl = worker.MaxWorkloadTokenTTL
	}
	return worker.NewWorkloadTokenIssuer(priv, ttl, "aegis-gateway", "aegis-egress-broker")
}

func loadConfiguredAccountCandidates() []budget.AccountCandidate {
	raw := strings.TrimSpace(os.Getenv("AEGIS_PROVIDER_ACCOUNTS_JSON"))
	if raw == "" {
		return nil
	}
	var out []budget.AccountCandidate
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		log.Printf("gatewayd: ignoring invalid AEGIS_PROVIDER_ACCOUNTS_JSON: %v", err)
		return nil
	}
	return out
}

func handleACPPermissionRequest(
	ctx context.Context,
	store router.ApprovalStore,
	notifier approval.Notifier,
	replyFn func(ctx context.Context, replySubject, requestID, approvalID, decision, optionID, decidedBy string) error,
	req gateway.PermissionRequestPayload,
) {
	if store == nil || req.RequestID == "" {
		return
	}
	rc := capability.RiskWriteShared
	switch strings.ToLower(strings.TrimSpace(req.RiskClass)) {
	case string(capability.RiskRead):
		rc = capability.RiskRead
	case string(capability.RiskWriteLocal), "write.isolated":
		rc = capability.RiskWriteLocal
	case string(capability.RiskDestructive):
		rc = capability.RiskDestructive
	}
	// migration 0007_approvals CHECK constraint only permits ('write.local','write.shared','destructive').
	// Map RiskRead (or invalid) -> RiskWriteLocal while preserving original_risk_class in Payload.
	persistedRC := rc
	if persistedRC == capability.RiskRead || !persistedRC.Valid() {
		persistedRC = capability.RiskWriteLocal
	}
	timeout := time.Duration(req.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 120 * time.Second
	}
	principal := req.PrincipalID
	if principal == "" {
		principal = "node:" + req.NodeID
	}
	ap := capability.Approval{
		ID:          "apr_" + req.RequestID,
		RunID:       req.RunID,
		PrincipalID: principal,
		WorkspaceID: req.WorkspaceID,
		Action:      "acp.permission:" + req.ToolTitle,
		RiskClass:   persistedRC,
		Payload: map[string]any{
			"request_id":          req.RequestID,
			"node_id":             req.NodeID,
			"tool_title":          req.ToolTitle,
			"tool_kind":           req.ToolKind,
			"original_risk_class": req.RiskClass,
			"options":             req.Options,
			"question":            req.Question,
			"reply_subject":       req.ReplySubject,
		},
		State:     capability.ApprovalPending,
		CreatedAt: time.Now().UTC(),
		ExpiresAt: time.Now().UTC().Add(timeout),
	}
	if err := store.Create(ctx, ap); err != nil {
		lowerErr := strings.ToLower(err.Error())
		if errors.Is(err, approval.ErrApprovalConflict) || strings.Contains(lowerErr, "duplicate") || strings.Contains(lowerErr, "23505") {
			return
		}
		log.Printf("gatewayd: ACP permission approval create failed for %s (%s): %v — failing closed", req.RequestID, ap.ID, err)
		if replyFn != nil && req.ReplySubject != "" {
			_ = replyFn(ctx, req.ReplySubject, req.RequestID, ap.ID, "deny", "", "system:fail_closed")
		}
		return
	}
	if router.ApprovalCardHook != nil {
		router.ApprovalCardHook(ctx, ap, "open")
	}
	if notifier != nil {
		evtBody, _ := json.Marshal(map[string]any{
			"approval_id":  ap.ID,
			"workspace_id": ap.WorkspaceID,
			"action":       ap.Action,
			"risk_class":   ap.RiskClass,
			"event":        "approval.pending",
		})
		_ = notifier.Send(ctx, ap.WorkspaceID, "approval.pending", evtBody)
	}
}

func redactAddrURL(raw string) string {
	if !strings.Contains(raw, "://") {
		return raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return "<invalid-url>"
	}
	return u.Redacted()
}

func main() {
	cfg := config.FromEnv()

	// F4 Task 11: wire the F7 NATS run.cancel subject. Per F4 design D4,
	// when an approval is denied the gateway publishes a run.cancel event
	// to aegis.v1.<workspace_id>.run.cancel so the node holding the run
	// stops the agent. Failure is non-fatal — without NATS the
	// cancel hook degrades to a no-op (dev mode).
	if cfg.NATSURL != "" {
		if err := router.WireNATSCancel(cfg.NATSURL); err != nil {
			log.Printf("aegis-gateway: cancel wire failed, runs cannot be cancelled: %v", err)
		} else {
			log.Printf("aegis-gateway: F7 cancel channel wired to %s", redactAddrURL(cfg.NATSURL))
		}
	}

	// F5: load aegis_routing.yaml (per-workspace approvers/on_call +
	// optional webhook URL + signing key). Path configurable via env.
	routingPath := os.Getenv("AEGIS_ROUTING_CONFIG")
	if routingPath == "" {
		routingPath = "aegis_routing.yaml"
	}
	var routingCfg *approval.RoutingConfig
	if rc, err := approval.LoadRoutingConfig(routingPath); err != nil {
		log.Printf("aegis-gateway: F5 routing config not loaded (%v) — running without per-workspace routing", err)
	} else {
		routingCfg = rc
		log.Printf("aegis-gateway: F5 routing config loaded from %s (%d route(s))", routingPath, len(rc.Routes))
	}

	// F12 D7: load aegis_interceptors.yaml (centralized interceptor
	// policy). Path configurable via env. The policy is validated at
	// startup; distribution to nodes via NATS is wired in F12.1+.
	interceptorPath := os.Getenv("AEGIS_INTERCEPTOR_CONFIG")
	if interceptorPath == "" {
		interceptorPath = "aegis_interceptors.yaml"
	}
	if pol, err := router.LoadInterceptorPolicy(interceptorPath); err != nil {
		log.Printf("aegis-gateway: F12 interceptor policy not loaded (%v) — running without centralized policy", err)
	} else {
		log.Printf("aegis-gateway: F12 interceptor policy loaded from %s (%d hook(s))", interceptorPath, len(pol.Hooks))
	}

	// F5: build the idempotency store (24h Redis primary, in-memory
	// fallback per design D6). Real Redis would replace this with
	// approval.NewRedisStore(redisAddr, 24h) — where redisAddr is the
	// AEGIS_REDIS_ADDR value, i.e. "host:port" (a redis:// URL is also
	// accepted, but host:port is what the variable means everywhere
	// else; see internal/automation/lock.go for the same rule).
	idem := approval.NewInMemoryStore(24 * time.Hour)

	// F5: build the notifier (Email dev-mode no-op + Webhook HMAC).
	emailNotifier := approval.NewEmailNotifier(os.Getenv("AEGIS_SMTP_URL"))
	var webhookNotifier approval.Notifier
	if routingCfg != nil {
		webhookNotifier = approval.NewWebhookNotifier(sharedSecret("AEGIS_WEBHOOK_SECRET"), routingCfg.WebhookURLs())
	}
	deciders := loadApprovalDeciders(routingCfg)

	// Audit ledger (F3 S6). The append-only hash-chained ledger IS the chain
	// of trust, so it must never degrade silently.
	//
	// Before this: cmd/gatewayd never set Config.AuditLedger, and
	// cmd/gateway/main.go falls back to audit.NoopLedger{} when it is nil. The
	// shipped binary therefore DISCARDED every audit event, while
	// `aegis-cli audit verify` happily read a Postgres ledger that nothing
	// ever wrote to. A verifier for a chain with no writer is worse than no
	// verifier, because it looks like evidence.
	//
	// Fail-closed: a deployment that CONFIGURES a DSN and cannot reach it must
	// not start. Refusing to boot is loud; recording nothing is silent.
	//
	// One DSN serves both Postgres-backed subsystems below, and the same rule
	// applies to each: configured-but-unreachable is fatal, unconfigured is a
	// loud warning. Nothing degrades to a no-op while claiming to work.
	dsn := os.Getenv("AEGIS_PG_DSN")

	// Open one shared, bounded PostgreSQL connection pool for all gatewayd
	// stores (both pgxpool and stdlib database/sql adapters) instead of 14
	// separate unbounded pools per replica.
	var sharedPool *pgxpool.Pool
	var sharedSQLDB *sql.DB
	if dsn != "" {
		sp, perr := pgpoolcfg.NewPool(context.Background(), dsn, pgpoolcfg.DefaultSharedMaxConns, "AEGIS_PG_MAX_CONNS")
		if perr != nil {
			log.Fatalf("gatewayd: AEGIS_PG_DSN is set but shared postgres pool failed to open: %v", perr)
		}
		pctx, pcancel := context.WithTimeout(context.Background(), 10*time.Second)
		perr = sp.Ping(pctx)
		pcancel()
		if perr != nil {
			sp.Close()
			log.Fatalf("gatewayd: AEGIS_PG_DSN is set but postgres is unreachable: %v", perr)
		}
		sharedPool = sp
		sharedSQLDB = pgpoolcfg.OpenSharedSQLDB(sharedPool)
		defer sharedPool.Close()
		defer sharedSQLDB.Close()
		log.Printf("gatewayd: shared postgres pool opened (max_conns=%d)", sharedPool.Config().MaxConns)
	}

	var auditLedger audit.Ledger
	if sharedSQLDB != nil {
		l := audit.NewPostgresLedgerWithDB(sharedSQLDB)
		// Every authenticated request appends a row, and the hash chain takes a
		// cluster-wide advisory lock per write — one lock per row puts a hard
		// ceiling on the whole gateway. Group commit keeps Append synchronous
		// (the caller still gets its ledger_seq or the real error) while the
		// lock, the prev_hash read and the INSERT are paid once per batch.
		// Close drains whatever is still queued, so shutdown loses nothing.
		batched := audit.NewBatchingLedger(l, audit.DefaultBatchSize, audit.DefaultBatchWait)
		auditLedger = watchLedger(batched, metrics.Default.Ops)
		defer batched.Close()
		log.Printf("gatewayd: audit ledger -> postgres (append-only, hash-chained, group commit %d rows/%s)",
			audit.DefaultBatchSize, audit.DefaultBatchWait)
	} else {
		auditLedger = audit.NoopLedger{}
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - the audit ledger is a NO-OP and NOTHING is recorded")
	}

	// Approval store (F5.1). Same rule as the ledger, for the same reason. The
	// no-op adapter this replaces acknowledged every human decision and stored
	// none of them: Create/Update returned nil without touching the database,
	// and List was always empty.
	var approvalStore approvalStoreWithPending
	if sharedSQLDB != nil {
		st := approval.NewPostgresApprovalStoreWithDB(sharedSQLDB)
		approvalStore = &cardHookedApprovalStore{approvalStoreWithPending: st}
		defer st.Close()
		log.Printf("gatewayd: approval store -> postgres")
	} else {
		approvalStore = approvalStoreAdapter{}
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - approval decisions are acknowledged but NOT persisted")
	}
	closePrincipals := wirePrincipals(context.Background(), dsn, sharedSQLDB)
	defer closePrincipals()
	closeWorkspaces := wireWorkspaces(context.Background(), dsn, sharedSQLDB)
	defer closeWorkspaces()

	// Task budget + run accounting (F6 D8). The budget engine, its schema and
	// its tests all existed, and NOTHING in a running gateway ever charged a
	// cent: TryCharge had no production caller. The accountant closes the loop
	// by charging from the run events the NATS consumer already sees, which is
	// also why it needs no new subscription.
	var taskBudget budget.TaskBudget
	var runObserver budget.RunObserver
	var reportPools func(context.Context, metrics.Ops)
	if sharedPool != nil {
		tb := budget.NewPostgresTaskBudgetWithPool(sharedPool)
		taskBudget = tb
		defer tb.Close()
		rate := budget.DefaultRuntimeRate
		if v := os.Getenv("AEGIS_RUNTIME_TENTHS_PER_HOUR"); v != "" {
			n, perr := strconv.Atoi(v)
			switch {
			case perr != nil || n < 0:
				log.Printf("gatewayd: AEGIS_RUNTIME_TENTHS_PER_HOUR=%q is not a non-negative integer; keeping the default %d", v, rate.TenthsPerHour)
			default:
				rate = budget.RuntimeRate{TenthsPerHour: n}
			}
		}
		runObserver = budget.NewRunAccountant(tb, rate)
		log.Printf("gatewayd: task budget -> postgres (runtime %d tenths/hour)", rate.TenthsPerHour)
	} else {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - dispatch accepts a budget_usd but nothing is ever charged")
	}

	// Run state. The gateway already kept budgets, approvals and the audit
	// ledger in Postgres, but run state was an in-process map - so a restart
	// lost the task tree while every ceiling survived. The operator view then
	// showed money being spent against run lists that no longer existed.
	var runStore cluster.RunStore
	if sharedSQLDB != nil {
		rs := cluster.NewPostgresRunStoreWithDB(sharedSQLDB)
		runStore = rs
		defer rs.Close()
		log.Printf("gatewayd: run state -> postgres (task tree survives a restart)")
	} else {
		runStore = cluster.NewRunStateStore()
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - run state is in-process and the task tree is LOST on restart")
	}

	// F2 Task 7: node registry shared by the tunnel endpoint (node
	// registration + heartbeat) and the dispatch worker (PickNode).
	reg := cluster.NewRegistry()

	// F-learnings Task 1: declarative permission policy (arch 10.5).
	// Unset path = the built-in policy (NewApp applies it). A
	// CONFIGURED path that fails to load is fatal for the same reason the
	// ledger is: a policy that fails must never degrade into allow-all.
	var mcpPolicy *approval.PolicyConfig
	if policyPath := os.Getenv("AEGIS_PERMISSIONS_PATH"); policyPath != "" {
		pc, err := approval.LoadPolicyConfig(policyPath)
		if err != nil {
			log.Fatalf("gatewayd: AEGIS_PERMISSIONS_PATH is set but the policy failed to load: %v", err)
		}
		mcpPolicy = pc
		log.Printf("gatewayd: MCP permission policy loaded from %s (%d rule(s); empty rules ask for every tool)", policyPath, len(pc.Rules))
	} else {
		log.Printf("gatewayd: AEGIS_PERMISSIONS_PATH is unset - built-in MCP policy: read-only tools run, everything else asks")
	}

	// F13 full pass: automations persist when a DSN is configured; dev
	// keeps the in-process store (loud: schedules lost on restart).
	// F13 full pass: Redis occurrence lock - two gateway instances must
	// never double-fire. Unset redis = no cross-process lock (loud).
	var automationLocker automation.OccurrenceLocker
	if cfg.RedisAddr != "" {
		lk, lerr := automation.NewRedisOccurrenceLocker(context.Background(), cfg.RedisAddr)
		if lerr != nil {
			log.Printf("gatewayd: WARNING automation occurrence lock unavailable: %v", lerr)
		} else {
			automationLocker = lk
			defer lk.Close()
			log.Printf("gatewayd: automation occurrence lock -> redis")
		}
	} else {
		log.Printf("gatewayd: WARNING AEGIS_REDIS_ADDR is unset - automations run WITHOUT the cross-process lock (single instance only)")
	}
	var automationStore automation.AutomationStore
	if sharedPool != nil {
		as := automation.NewPostgresAutomationStoreWithPool(sharedPool)
		automationStore = as
		defer as.Close(context.Background())
		log.Printf("gatewayd: automation store -> postgres")
	} else {
		automationStore = automation.NewInMemoryAutomationStore()
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - automation schedules are LOST on restart")
	}
	var followupDisp atomic.Pointer[router.FollowupDispatcher]
	var reviewTurnCounter atomic.Int64

	// F16: work item runtime (blueprint driver + gates + evidence). Wired only
	// with Postgres, matching the other durable stores above; F16-L1 keeps every
	// stage dispatch on the existing queue.Enqueue path (no second run system).
	var factoryStore router.FactoryStore
	var prs *pullRequests
	var factoryGit router.FactoryGitFetcher
	var workItemSvc *workitem.Service
	var workerSvc *worker.Service
	var evalDeps *router.EvalDeps
	var webhookDeps *router.WebhookDeps
	var integrationDeps *router.FactoryIntegrationDeps
	var f20Deps *router.F20Deps
	var f21Deps *router.F21Deps
	var cronStore automation.CronStore
	var accounts *serviceAccounts
	var opsPool *pgxpool.Pool
	var chatEnq queue.Enqueuer
	decisionCli := initDecisionClientFromEnv()
	if sharedPool != nil {
		pool := sharedPool
		opsPool = pool

		defStore := definition.NewPostgresStore(pool)
		factoryStore = defStore
		factoryGit = definition.NewGitClient()

		var wiEnq queue.Enqueuer
		if q, qerr := queue.New(cfg.RedisAddr); qerr == nil {
			wiEnq = q
			chatEnq = q
		} else {
			log.Printf("gatewayd: WARNING F16 work-item dispatch disabled - queue unavailable: %v", qerr)
		}

		gateTTL := int64(0)
		if v := os.Getenv("AEGIS_GATE_TTL_SECONDS"); v != "" {
			if n, herr := strconv.ParseInt(v, 10, 64); herr == nil && n > 0 {
				gateTTL = n
			} else {
				log.Printf("gatewayd: AEGIS_GATE_TTL_SECONDS=%q is not a positive integer; using the default", v)
			}
		}
		var stageTimeout time.Duration
		if v := os.Getenv("AEGIS_STAGE_TIMEOUT"); v != "" {
			if d, derr := time.ParseDuration(v); derr == nil && d > 0 {
				stageTimeout = d
			} else {
				log.Printf("gatewayd: AEGIS_STAGE_TIMEOUT=%q is not a positive duration; using the default", v)
			}
		}

		var scoring *factoryScoring
		spend := newFactorySpend(pool, taskBudget)
		accounts = newServiceAccounts(pool, spend, runStore)
		runObserver = spend.observe(runObserver)
		reportPools = spend.runPoolReport

		// F17: worker runtime resolver (config/skills/router/prompt + snapshots).
		workerSvc = &worker.Service{
			Store:                worker.NewPostgresStore(pool),
			Definitions:          defStore,
			Budget:               taskBudget,
			WorkspaceMode:        os.Getenv("AEGIS_WORKSPACE_MODE"), // sovereign|hybrid|cloud
			SovereignLocalModels: sovereignLocalModels(),
			MaxPromptTokens:      workerPromptMaxTokens(),
			WorkloadTokenIssuer:  workloadTokenIssuer(stageTimeout),
		}

		var workItemGrounding func(ctx context.Context, workspaceID, query string) string
		if kp := knowledge.NewFromEnv(); kp != nil {
			sovereignMode := strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MODE")), "sovereign")
			workItemGrounding = func(ctx context.Context, workspaceID, query string) string {
				if !knowledge.NeedsGroundingSemantic(ctx, decisionCli, sovereignMode, query, "slow", true) {
					return ""
				}
				snips, _ := kp.Retrieve(ctx, knowledge.RetrieveQuery{
					WorkspaceID: workspaceID,
					Query:       query,
					Deadline:    400 * time.Millisecond,
				})
				return knowledge.JoinGrounding(snips)
			}
		}

		workerSvc.PromptClassifier = initPromptClassifier(decisionCli)
		prs = newPullRequests(pool, runStore)
		prs.ledger = auditLedger
		prs.decision = decisionCli
		workItemSvc = workitem.NewService(accounts.bind(workitem.Config{
			Store:                workitem.NewPostgresStore(pool),
			Factory:              defStore,
			Enqueuer:             spend.gate(wiEnq),
			Budget:               taskBudget,
			Approvals:            notifyGates(approvalStore, newFanOutNotifier(emailNotifier, webhookNotifier)),
			Ledger:               auditLedger,
			Resolver:             workerSvc,
			ReplySink:            nil, // replies are relayed from the event log (wire_replies.go)
			CancelRun:            router.EmitRunCancel,
			SpendCapExceeded:     newSpendCapChecker(pool),
			RecordRiskAssessment: newRiskAssessmentRecorder(pool),
			DecisionClient:       decisionCli,
			RunRecorder: func(runID, taskID, workspaceID, lane, promptPreview, startedBy string) {
				if runStore == nil || runID == "" {
					return
				}
				now := time.Now().UTC()
				runStore.SetRecord(cluster.RunRecord{
					RunID:         runID,
					TaskID:        taskID,
					WorkspaceID:   workspaceID,
					Status:        cluster.RunQueued,
					Lane:          lane,
					PromptPreview: promptPreview,
					StartedBy:     startedBy,
					CreatedAt:     now,
					UpdatedAt:     now,
				})
			},
			OnTerminal: func(wi workitem.WorkItem) {
				if scoring != nil {
					go scoring.scoreItem(wi.ID)
				}
				// Told inside the transaction that ends the item.
				time.AfterFunc(time.Second, func() { prs.onFinished(wi, workItemSvc) })
			},
			Grounding:      workItemGrounding,
			Documents:      documentsFor(pool),
			Hold:           prs.hold,
			Quota:          workitem.PostgresQuota{Pool: pool},
			Lessons:        prs.lessonsFor,
			Memory:         memoryForItem(pool),
			Decisions:      prs.decided.forRun,
			SessionHistory: newSessionHistory(cfg.NATSURL),
			OnDecision:     prs.decided.onItem,
			Playbooks:      playbooksFor(pool),
			OnBlocked:      prs.onBlocked,
			Publish:        prs.requestFunc(),
			GateTTLSeconds: gateTTL,
			StageTimeout:   stageTimeout,
		}))

		// F18/F19/F20: production eval, integration and improvement/metrics/artifacts.
		wiStore := workitem.NewPostgresStore(pool)
		evalDeps, webhookDeps, integrationDeps, f20Deps, f21Deps, cronStore = wireFactoryPhases(
			pool, defStore, wiStore, workItemSvc, workerSvc, auditLedger, taskBudget, accounts.enqueuer(wiEnq),
		)
		wireDecisionFactoryHooks(decisionCli, evalDeps, f20Deps)
		if evalDeps != nil {
			log.Printf("gatewayd: F18 eval routes wired -> postgres")
		}
		if webhookDeps != nil {
			log.Printf("gatewayd: F19 webhook ingress + integration routes wired -> postgres")
		}
		if f20Deps != nil {
			log.Printf("gatewayd: F20 improvement/metrics/artifacts routes + 2 MCP tools wired -> postgres")
		}

		if evalDeps != nil && evalDeps.Service != nil {
			scoring = newScoring(pool, evalDeps.Service, wiStore, workItemSvc, taskBudget)
			go scoring.run(context.Background())
		}

		// Hook the approval broker's persisted decisions to the gate driver.
		// The decision endpoint persists through ApprovalStore.Update, so the
		// wrapper chains the hook after a successful write for factory.gate.
		approvalStore = &gateHookedApprovalStore{
			approvalStoreWithPending: approvalStore,
			hook:                     workItemSvc.OnGateApproval,
		}

		router.RunCancelledHook = func(ctx context.Context, runID, cancelledBy string) {
			if workItemSvc == nil || !strings.HasPrefix(runID, "run_") {
				return
			}
			hctx, hcancel := context.WithTimeout(ctx, 15*time.Second)
			defer hcancel()
			if err := workItemSvc.OnRunTerminal(hctx, runID, "CANCELLED", "", nil, "run_cancelled", "cancelled by "+cancelledBy); err != nil && !errors.Is(err, workitem.ErrNotFound) {
				log.Printf("gatewayd: F16 run cancel hook %s: %v", runID, err)
			}
		}

		// F16-F5: the NATS tap drives OnRunTerminal only for terminal run
		// events. nats_consumer delivers the tap exclusively when the bus URL
		// has TLS + credentials; a plaintext bus disables the tap loudly and
		// the reconcile tick remains the safety net.
		// Every consumer of finished runs registers its own hook, so adding one
		// does not mean editing the others.
		var runHooks runEventHooks
		runHooks.add(func(ev gateway.RunEvent) {
			if ev.Terminal && strings.HasPrefix(ev.TaskID, "auto:") {
				dec := automation.CheckRoutineQuietOutput(ev.OutputText, "side")
				if dec.Suppress {
					log.Printf("gatewayd: quiet routine exit suppressed for %s (%s, scope=%s)", ev.RunID, dec.Reason, dec.ThreadScope)
				}
			}
		})
		runHooks.add(func(ev gateway.RunEvent) {
			if ev.Terminal {
				turns := int(reviewTurnCounter.Add(1))
				if should, reason := knowledge.ShouldTriggerMemoryReview(knowledge.ReviewInput{TurnsSinceReview: turns}); should {
					reviewTurnCounter.Store(0)
					log.Printf("gatewayd: memory review threshold reached (%s, turns=%d)", reason, turns)
				}
			}
		})
		runHooks.add(func(ev gateway.RunEvent) {
			if fd := followupDisp.Load(); ev.Terminal && strings.HasPrefix(ev.RunID, "run_") && fd != nil {
				fctx, fcancel := context.WithTimeout(context.Background(), 15*time.Second)
				if _, _, ferr := fd.DrainCompletedRun(fctx, ev.RunID); ferr != nil {
					log.Printf("gatewayd: follow-up drain %s: %v", ev.RunID, ferr)
				}
				fcancel()
			}
		})
		runHooks.add(func(ev gateway.RunEvent) {
			if workItemSvc == nil || !ev.Terminal || !strings.HasPrefix(ev.RunID, "run_") {
				return
			}
			hctx, hcancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer hcancel()
			output, code := stageResult(ev)
			if err := workItemSvc.OnRunTerminal(hctx, ev.RunID, ev.State, ev.OutputText, output, code, ev.ErrMsg); err != nil && !errors.Is(err, workitem.ErrNotFound) {
				log.Printf("gatewayd: F16 run terminal hook %s: %v", ev.RunID, err)
			}
		})
		// Registered after F16 so the run's output is already stored.
		if scoring != nil {
			runHooks.add(func(ev gateway.RunEvent) {
				if ev.Terminal && strings.HasPrefix(ev.RunID, "run_") {
					go scoring.scoreRun(ev.RunID)
				}
			})
		}
		if f20Deps != nil && f20Deps.SelfImprove != nil {
			f20Deps.SelfImprove.Approval = approvalStore
			runHooks.add(improvementResultHook(f20Deps.SelfImprove))
			sweepImprovements(f20Deps.SelfImprove, stageTimeout)
			go every(context.Background(), improvementPoll(), func(ctx context.Context) error {
				return tickImprovements(ctx, f20Deps.SelfImprove, pool, prs.github, prs.hold, accounts.improver)
			})
		}
		gateway.SetRunEventListener(runHooks.dispatch)
		log.Printf("gatewayd: F16 work item service -> postgres (tick every 10s; run-event tap requires trusted NATS bus)")
	} else {
		log.Printf("gatewayd: WARNING AEGIS_PG_DSN is unset - F16 work items, gates and blueprint runtime are NOT mounted")
	}
	// F17-Δ5..Δ10 live stores initialized before NewApp so approval, auth,
	// notification & webhook hooks write straight into Postgres 0024–0027.
	cardStore := approval.NewCardStateStore()
	webhookHist := automation.NewWebhookCallHistory(500)
	followups, _ := queue.NewFollowupQueue("data/followup_queue.json")
	autoPolicy := approval.NewAutomationPolicyStore("data/approval_automation_policy.json")
	mcpAccess := router.NewMCPAccessStore()
	notifyReg := approval.NewNotificationRegistry()
	authJournal := audit.NewAuthEventJournal(256)
	worker.SetPersonaDir(filepath.Join("data", "personas"))
	skillLib := worker.NewLocalSkillLibrary(filepath.Join("data", "skills"))
	var opsDB *router.OpsPGStore
	if opsPool != nil {
		opsDB = router.NewOpsPGStore(opsPool)
		if ver, _, serr := opsDB.SchemaVersionStatus(context.Background()); serr == nil {
			if ok, msg := cluster.CheckSchemaVersionRange(ver, 24); !ok {
				log.Printf("gatewayd: WARNING schema version check (version=%d): %s", ver, msg)
			}
		}
		if webhookDeps != nil {
			webhookDeps.OpsDB = opsDB
			webhookDeps.MsgIdem = cluster.NewIdempotencyStore()
		}
		if revs, rerr := opsDB.ListSkillRevisions(context.Background()); rerr == nil {
			for _, rev := range revs {
				skillLib.HydrateRevision(rev)
			}
			if len(revs) > 0 {
				log.Printf("aegis-gateway: loaded %d local skill revision(s) from postgres", len(revs))
			}
		}
		if insts, ierr := opsDB.ListSkillInstalls(context.Background()); ierr == nil {
			for _, inst := range insts {
				skillLib.HydrateInstall(inst)
			}
		}
	}
	selfimprove.SkillDraftHook = func(ctx context.Context, p selfimprove.Proposal) {
		draft := worker.ProposeSkillDraft("si_"+p.ID, p.RunID, p.Title, time.Now().UTC())
		bundle := []byte("# " + draft.Name + "\n\n" + p.Title + "\n\n" + p.SummaryMD)
		rev, err := skillLib.Publish(draft.Name, bundle)
		if err != nil {
			log.Printf("gatewayd: persist skill draft %q failed: %v", draft.Name, err)
			return
		}
		if opsDB != nil {
			if _, perr := opsDB.InsertSkillRevision(ctx, rev.SkillID, rev.SHA256, rev.Path); perr != nil {
				log.Printf("gatewayd: postgres persist skill draft %q failed: %v", draft.Name, perr)
				return
			}
		}
		log.Printf("gatewayd: persisted skill draft %q rev=%d from self-improvement %s", rev.SkillID, rev.Revision, p.ID)
	}
	var permNotifier approval.Notifier
	permNotifier = &levelAwareNotifier{
		inner: newFanOutNotifier(emailNotifier, webhookNotifier),
		opsDB: opsDB,
		reg:   notifyReg,
	}
	wireRunCancelCascade(runStore, auditLedger)
	// Wire cross-process ACP onPermission NATS request-reply handler (§4.3).
	gateway.SetPermissionRequestHandler(func(ctx context.Context, req gateway.PermissionRequestPayload) {
		handleACPPermissionRequest(ctx, approvalStore, permNotifier, router.PublishPermissionReply, req)
	})
	router.PermissionReplyHook = func(ctx context.Context, a capability.Approval, decision, optionID, decidedBy string) error {
		replySubj, _ := a.Payload["reply_subject"].(string)
		reqID, _ := a.Payload["request_id"].(string)
		if replySubj == "" {
			return nil
		}
		return router.PublishPermissionReply(ctx, replySubj, reqID, a.ID, decision, optionID, decidedBy)
	}
	authCh := make(chan audit.AuthEvent, 256)
	authWorkerDone := make(chan struct{})
	go func() {
		defer close(authWorkerDone)
		for ev := range authCh {
			authJournal.Record(ev)
			if opsDB != nil {
				actx, acancel := context.WithTimeout(context.Background(), 3*time.Second)
				_ = opsDB.RecordAuthEvent(actx, ev)
				acancel()
			}
		}
	}()
	defer func() {
		auth.SetAuthEventHook(nil)
		close(authCh)
		<-authWorkerDone
	}()
	auth.SetAuthEventHook(func(_ context.Context, eventType, principalID, outcome, reason string) {
		ev := audit.AuthEvent{
			EventType:   eventType,
			PrincipalID: principalID,
			Outcome:     outcome,
			Reason:      reason,
			At:          time.Now().UTC(),
		}
		select {
		case authCh <- ev:
		default:
		}
	})
	router.ApprovalAutoPolicyHook = func(ctx context.Context, principalID string, risk capability.RiskClass) bool {
		if router.RiskRank(risk) >= router.RiskRank(capability.RiskWriteShared) {
			return false
		}
		if opsDB != nil {
			if allow, err := opsDB.GetApprovalAutoPolicy(ctx, principalID); err == nil {
				if allow {
					return true
				}
			}
		}
		return autoPolicy != nil && autoPolicy.AutoApproves(principalID)
	}
	router.MCPAccessCheckHook = func(ctx context.Context, principalID, toolName string) bool {
		if opsDB != nil {
			if allowed, configured, err := opsDB.CheckMCPAgentGrant(ctx, principalID, toolName); err == nil && configured {
				return allowed
			}
			if allowed, configured, err := opsDB.CheckMCPAgentGrant(ctx, principalID, "aegis"); err == nil && configured {
				return allowed
			}
		}
		if mcpAccess != nil {
			if allowed, configured := mcpAccess.CheckExplicit(principalID, toolName); configured {
				return allowed
			}
			if allowed, configured := mcpAccess.CheckExplicit(principalID, "aegis"); configured {
				return allowed
			}
		}
		return true
	}
	router.TunnelOpsHooks = &router.TunnelLifecycleHooks{
		OnIdentity: func(ctx context.Context, nodeID string) {
			if opsDB != nil {
				if tok, ferr := opsDB.AcquireRelayFence(ctx, nodeID, "gateway-primary"); ferr == nil {
					log.Printf("aegis-gateway: node %s relay fence token=%d", nodeID, tok)
				}
			}
		},
		OnMetrics: func(ctx context.Context, rec router.NodeMetricRecord) {
			if opsDB != nil {
				_ = opsDB.RecordNodeMetrics(ctx, rec)
			}
		},
	}
	router.ApprovalCardHook = func(ctx context.Context, a capability.Approval, state string) {
		card := approval.ApprovalCard{
			ApprovalID: a.ID,
			RunID:      a.RunID,
			Action:     a.Action,
			Summary:    string(a.RiskClass) + " approval for " + a.Action,
			State:      state,
			UpdatedAt:  time.Now().UTC(),
		}
		if state == "open" {
			cardStore.Open(card, card.UpdatedAt)
		} else {
			cardStore.Resolve(card.ApprovalID, state, card.UpdatedAt)
		}
		if opsDB != nil {
			_ = opsDB.UpsertApprovalCard(ctx, router.PGApprovalCard{
				ApprovalID: card.ApprovalID,
				RunID:      card.RunID,
				Action:     card.Action,
				Summary:    card.Summary,
				State:      card.State,
				UpdatedAt:  card.UpdatedAt,
			})
		}
	}
	// Reconcile any pre-existing pending approvals (including factory.gate)
	// into approval_cards on boot so /api/v1/approvals/cards is never missing
	// open items created before a restart or prior to hook wiring.
	if approvalStore != nil && router.ApprovalCardHook != nil {
		if pending, perr := approvalStore.List(context.Background(), capability.ApprovalPending, ""); perr == nil {
			for _, ap := range pending {
				router.ApprovalCardHook(context.Background(), ap, "open")
			}
		}
	}
	if webhookDeps != nil {
		webhookDeps.RecordCall = func(ctx context.Context, rec automation.WebhookCallRecord) {
			webhookHist.Record(rec)
			if opsDB != nil {
				_ = opsDB.RecordWebhookCall(ctx, router.PGWebhookCall{
					CallID:     rec.CallID,
					RuleID:     rec.RuleID,
					Source:     rec.Source,
					Outcome:    rec.Outcome,
					SkipReason: rec.SkipReason,
					ReceivedAt: rec.ReceivedAt,
				})
			}
		}
	}

	selfProt := newSelfProtection(cfg.RedisAddr)
	defer selfProt.close()
	runObserver = selfProt.observe(wireAutomationSafetyObserver(runObserver, automationStore, auditLedger))
	sessionSerializer := queue.NewSessionSerializer()
	watch := newRunWatch(wrapRunObserverWithSessions(runObserver, sessionSerializer))
	runEvents := keepRunEvents(opsPool)
	defer runEvents.Close()
	runTokens := router.NewRunTokens(runTokenKey(), runStore)
	if accounts != nil {
		runTokens.Accounts = accounts.store.Principal
	}
	app := gateway.NewApp(gateway.Config{
		ServiceAccounts: accounts.accounts(),
		GuardEnqueuer:   accounts.enqueuer,
		HTTPAddr:        cfg.HTTPAddr,
		NATSURL:         cfg.NATSURL,
		RedisAddr:       cfg.RedisAddr,
		WorkspaceMount:  cfg.WorkspaceMount,
		ShutdownTimeout: cfg.ShutdownTimeout,
		// Real OIDC: when AEGIS_OIDC_ISSUER is set the gateway uses the
		// Keycloak/OIDC IdentityProvider (no mock). Leave unset + AEGIS_DEV_AUTH=1
		// for dev-only mock. This is how a production UI (Keycloak login) can
		// control the system: the token carries aegis_workspaces + aegis_flags.
		OIDCIssuer:   os.Getenv("AEGIS_OIDC_ISSUER"),
		OIDCAudience: os.Getenv("AEGIS_OIDC_AUDIENCE"),
		// F5 approval deps — when ApprovalStore is non-nil, the F5
		// variant of the approval endpoints is mounted.
		ApprovalNotifier: permNotifier,
		ApprovalIdem:     idem,
		ApprovalRouting:  routingCfg,
		ApprovalStore:    approvalStore,
		AuditLedger:      auditLedger,
		TaskBudget:       taskBudget,
		RunObserver:      watch,
		RunStore:         runStore,
		ApprovalDeciders: deciders,
		MCPPolicy:        mcpPolicy,
		RunTokens:        runTokens,
		// F13 v1: in-process automation store - schedules are LOST on
		// restart until the Postgres store lands (spec 2026-09-15 sec 2).
		AutomationStore:  automationStore,
		AutomationLocker: automationLocker,
		// F15/F16: factory definition routes + work item routes/MCP tools.
		// All nil when AEGIS_PG_DSN is unset, so nothing mounts in dev.
		FactoryStore:           factoryStore,
		FactoryGit:             factoryGit,
		FactoryDigest:          newFactoryDigestSource(opsPool),
		WorkItemService:        workItemSvc,
		WorkerService:          workerSvc,
		FactoryPlanner:         newFactoryPlanner(workerSvc, reg),
		EvalDeps:               evalDeps,
		IntegrationWebhookDeps: webhookDeps,
		IntegrationDeps:        integrationDeps,
		F20Deps:                f20Deps,
		F21Deps:                f21Deps,
	})
	var statusWebhookNotifier *approval.WebhookNotifier
	if statusURL := strings.TrimSpace(os.Getenv("AEGIS_STATUS_WEBHOOK_URL")); statusURL != "" {
		statusWebhookNotifier = approval.NewWebhookNotifier(sharedSecret("AEGIS_WEBHOOK_SECRET"), map[string]string{"cluster": statusURL})
		go func() {
			sctx, scancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer scancel()
			_ = statusWebhookNotifier.SendStatusWebhook(sctx, "cluster", "gatewayd", "up", "gateway booted")
		}()
	}

	// F1 Task 3 / F2 Task 7: node registry shared by the tunnel endpoint (node
	// registration + heartbeat) and the dispatch worker (PickNode).
	nodeToken := strings.TrimSpace(os.Getenv(router.NodeTokenEnv))
	if nodeToken == "" {
		log.Printf("gatewayd: WARNING %s is unset - node tunnels are REFUSED (only loopback nodes are accepted, and only with AEGIS_DEV_AUTH=1)", router.NodeTokenEnv)
	}
	if cfg.TLSClientCRLFile != "" && cfg.TLSClientCAFile == "" {
		log.Fatalf("aegis-gateway: AEGIS_TLS_CLIENT_CRL_FILE needs AEGIS_TLS_CLIENT_CA_FILE: without it no node certificate is checked")
	}
	revocations, err := tlspkg.LoadRevocations(cfg.TLSClientCRLFile, cfg.TLSClientCAFile)
	if err != nil {
		log.Fatalf("aegis-gateway: %v", err)
	}
	certRevocations := newNodeCertRevocationManager(revocations, opsPool, reg, auditLedger)
	router.RegisterTunnelRoute(app.App, reg, nodeToken, cfg.TLSClientCAFile != "", certRevocations.IsRevoked)

	// F17-Δ4 #7 & #10: unified Attention Queue + compact MCP tool discovery.
	router.RegisterAttentionRoutes(app.API, approvalStore, runStore, router.NewPGSearchInboxProvider(opsPool))
	router.RegisterMCPDiscoveryRoutes(app.App, app.IDP, app.MCPRegistry, auditLedger)
	router.RegisterKnowledgeRoutes(app.API, opsPool)
	var kbProv knowledge.Provider
	if pgProv := knowledge.NewFromPoolEnv(opsPool); pgProv != nil {
		kbProv = pgProv
	}
	registerKnowledgeMCP(app.MCPRegistry, opsPool, kbProv, decisionCli)
	_ = registerExternalAgents(app.API, opsPool)
	registerSandboxOps(app.API)
	registerDifyOps(app.API, opsPool)
	router.RegisterPolicyConfigRoutes(app.API, auditLedger)
	router.RegisterServiceAccountRoutes(app.API, accounts.accounts(), auditLedger)
	registerWorkItemWatchdogRoutes(app.API, opsPool, auditLedger)
	registerMCPGovernanceRoutes(app.API, auditLedger)
	registerToolResults(app, opsPool, runEvents, runStore)
	registerCommentsAndChatRoutes(app.API, workItemSvc, factoryStore, opsPool, auditLedger, chatEnq, runStore)
	registerChatConnectorAndProbeRoutes(app.API)
	registerPrivacyIdentityRoutes(app.API, opsPool, auditLedger)
	registerRuntimeRecoveryRoutes(app.API, opsPool, auditLedger)
	registerSkillsAndBundleRoutes(app.API, factoryStore)
	registerSearchAndInboxRoutes(app.API, opsPool)
	registerOrgRoutes(app.API, opsPool, auditLedger)
	registerMemoryRoutes(app.API, opsPool, auditLedger)
	registerFactoryQualityRoutes(app.API, opsPool, auditLedger)
	registerOpsProviders(app, opsPool, auditLedger)
	if prs != nil {
		router.RegisterPublicationRoutes(app.API, factoryStore, prs.store, prs.learned, workItemSvc, auditLedger)
		router.RegisterDecisionRoutes(app.API, factoryStore, prs.decided.PostgresStore)
		router.RegisterDecisionMCPTool(app.MCPRegistry, prs.decided.PostgresStore, runStore)
		registerPlaybooks(app, factoryStore, opsPool, runStore, auditLedger)
		registerDocPages(app, opsPool, auditLedger)
		registerAgentFS(app, opsPool, auditLedger)
		router.RegisterEngineQuotaRoutes(app.API, factoryStore, workitem.PostgresQuota{Pool: prs.pool}, auditLedger)
		prs.start(context.Background(), workItemSvc, cfg.NATSURL, newFanOutNotifier(emailNotifier, webhookNotifier))
	}
	pendingPrompts := registerStage4Governance(app, factoryStore, runStore, auditLedger, sessionSerializer)
	wireAuthz(context.Background(), app, opsPool, runStore)
	wireNodeDecisionProxy(context.Background(), decisionCli, runStore, app.MCPRegistry, cfg.NATSURL)
	wireDecisionPolicyGate(decisionCli, app.PolicyGate)

	// Admin Console /api/v1/nodes, /api/v1/nodes/revocations & /api/v1/factories/snapshots/gc
	// mounted on app.API so every request passes through audit.RecordMiddlewareFor (R1/R3).
	var standbyPub atomic.Pointer[queue.NatsDispatchPublisher]
	certRevocations.registerRoutesOnRouter(app.API)
	registerNodeAdminRoutesOnRouter(app.API, reg, auditLedger, func(nodeID string, active bool) {
		if pub := standbyPub.Load(); pub != nil {
			payload, _ := json.Marshal(map[string]bool{"active": active})
			if err := pub.PublishRaw(cluster.StandbySubject(nodeID), payload); err != nil {
				log.Printf("gatewayd: immediate standby publish %s: %v", nodeID, err)
			}
		}
	})
	registerSnapshotGCRouteOnRouter(app.API, opsPool)

	// Status endpoint for the end-to-end test console. S3-compliant:
	// requires a Bearer token via the same auth middleware as /api/v1.
	// Reports live gateway/redis/nats/node status by pinging each backend.
	app.App.Get("/status", auth.RequireBearerHandler(app.IDP), func(c fiber.Ctx) error {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()

		redisUp := false
		if q, err := queue.New(cfg.RedisAddr); err == nil {
			redisUp = q.Ping(ctx) == nil
		}
		natsUp := false
		if nc, err := nats.Connect(cfg.NATSURL); err == nil {
			natsUp = nc.Flush() == nil
			nc.Close()
		}
		nodes := reg.Online()
		ready := cluster.ReadinessState{
			PortOpen:     true,
			TunnelReady:  natsUp,
			PairingReady: len(nodes) > 0,
		}
		return c.JSON(fiber.Map{
			"gateway":   "up",
			"nats":      natsUp,
			"redis":     redisUp,
			"nodes":     len(nodes),
			"readiness": ready,
		})
	})

	// F13 full pass: automation tick every minute (interval triggers). The
	// tick rides the same enqueue choke point as every other dispatch.
	if autoQ, qerr := queue.New(cfg.RedisAddr); qerr == nil {
		var autoTickGuard automation.TickGuard
		autoTickOpts, closeAutoTickLimiter := buildAutomationTickOptions(cfg.RedisAddr, runStore, selfProt.tickOption())
		defer closeAutoTickLimiter()
		go func() {
			t := time.NewTicker(time.Minute)
			defer t.Stop()
			// Keep automation run IDs dot-free: '.' is a NATS subject token separator.
			rid := func() string { return time.Now().UTC().Format("20060102150405000000000") }
			for now := range t.C {
				autoTickGuard.Run(func() {
					if _, terr := automation.TickWithOptions(context.Background(), automationStore, selfProt.gateEnqueuer(accounts.enqueuer(autoQ)), automationLocker, rid, now, autoTickOpts...); terr != nil {
						log.Printf("gatewayd: automation tick: %v", terr)
					}
					if cronStore != nil && workItemSvc != nil {
						if _, terr := automation.CronTick(context.Background(), cronStore, f20CronCreate(workItemSvc), automationLocker, now, automation.WithCronSpread(15*time.Second), factoryPauseCronOption(factoryStore), quotaCronOption(workItemSvc)); terr != nil {
							log.Printf("gatewayd: F19 cron tick: %v", terr)
						}
					}
				})
			}
		}()
	} else {
		log.Printf("gatewayd: WARNING automation tick disabled - queue unavailable: %v", qerr)
	}
	closePreviewTickets := wirePreviewTicketStore(context.Background(), cfg.RedisAddr)
	defer closePreviewTickets()
	stopOutbox := wireOutboxDispatcher(context.Background(), dsn, sharedSQLDB, cfg.RedisAddr, automationStore, automationLocker, accounts.enqueuer)
	defer stopOutbox()
	// P1-F5: wire the EscalationWorker. P1-C4 made the decision endpoint
	// actually persist; the worker can now read pending approvals and
	// push them through the 1h→4h→24h chain. The current F5 stub store
	// returns no PendingIDs, so the worker logs a one-time "no source"
	// note and exits — F5.1+ replaces the stub with a real Postgres-backed
	// store that lists pending rows.
	stageStore := approval.NewStageStore()
	storeAdapter := approvalStore
	source := &approval.SourceFromStore{
		Store:    storeAdapter,
		Stages:   stageStore,
		BaseTime: escalationBaseTime(storeAdapter),
	}
	sink := &approval.SinkFromCallback{
		Set: func(_ context.Context, id string, st approval.Stage) error {
			stageStore.Set(id, st)
			return nil
		},
	}
	// The escalation transition writes to the SAME ledger the HTTP audit
	// middleware writes to. It used to be a separate NoopLedger, which meant
	// the auto-deny path recorded nothing even once the main ledger was real.
	escLedger := auditLedger
	transition := escalationTransition(storeAdapter, escLedger, permNotifier)
	approval.LogIfNothingToDo(source)
	worker := approval.WireWorker(source, sink, transition)
	// P1-F5: pass the MAIN shutdown context (not context.Background)
	// so the worker exits when the gateway receives SIGTERM/SIGINT.
	// (Defined later in main; capture into a closure variable.)
	mainCtx, mainStop := context.WithCancel(context.Background())
	go watch.run(mainCtx, reg, runStore, app.Hub)
	if reportPools != nil {
		go reportPools(mainCtx, metrics.Default.Ops)
	}
	worker.Start(mainCtx)
	defer func() {
		worker.Stop()
		mainStop()
	}()

	// F16 reconcile tick (design §9): polls pending gates, stage timeouts and
	// stale runs as the safety net behind the gate hook and NATS tap. Each item
	// is locked row-level by the service; per-item errors never stop the batch.
	if workItemSvc != nil {
		go func() {
			t := time.NewTicker(10 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-mainCtx.Done():
					return
				case <-t.C:
					tctx, tcancel := context.WithTimeout(mainCtx, 30*time.Second)
					if err := workItemSvc.Tick(tctx); err != nil {
						log.Printf("gatewayd: F16 work-item tick: %v", err)
					}
					tcancel()
				}
			}
		}()
	}

	// F2 Task 4/5: dispatch worker. Processes dispatch:run Asynq tasks:
	// picks the least-loaded online node (Dispatcher) and publishes the
	// dispatch to it over NATS
	// (aegis.v1.<ws>.run.<node_id>.<run_id>.dispatch). The node daemon
	// subscribes to that subject and spawns a container for the run.
	// Disabled when Redis or NATS is unavailable (dev mode).
	var dispatchSrv *asynq.Server
	var dispatchPub *queue.NatsDispatchPublisher
	var lastQueueDepth atomic.Int64
	var redisConnOpt asynq.RedisConnOpt
	workerUtilityMounted := false
	if cfg.RedisAddr != "" {
		opt, rerr := queue.ParseRedisConnOpt(cfg.RedisAddr)
		if rerr != nil {
			log.Printf("aegis-gateway: invalid AEGIS_REDIS_ADDR (%v) — Redis queue/inspector disabled", rerr)
		} else {
			redisConnOpt = opt
		}
	}
	if redisConnOpt != nil && cfg.NATSURL != "" {
		disp := cluster.NewDispatcher(reg)
		pub, err := queue.NewNatsDispatchPublisher(cfg.NATSURL)
		if err != nil {
			log.Printf("aegis-gateway: dispatch publisher failed (%v) — dispatch worker disabled", err)
		} else {
			dispatchPub = pub
			standbyPub.Store(pub)
			pub.Confirms = confirmsDispatch(reg)
			router.RegisterRunSteerRoutes(app.API, runStore, pub)
			mcpReg := router.NewMCPServerRegistry()
			if opsDB != nil {
				if specs, lerr := opsDB.ListMCPServers(context.Background()); lerr == nil {
					for _, sp := range specs {
						_ = mcpReg.Upsert(sp)
					}
					if len(specs) > 0 {
						log.Printf("aegis-gateway: loaded %d MCP server(s) from postgres", len(specs))
					}
				}
				if grants, gerr := opsDB.ListMCPAgentGrants(context.Background()); gerr == nil {
					for _, g := range grants {
						mcpAccess.Hydrate(g.AgentID, g.ServerName, g.Allowed)
					}
					if len(grants) > 0 {
						log.Printf("aegis-gateway: loaded %d MCP agent grant(s) from postgres", len(grants))
					}
				}
				mcpReg.SetPersistence(
					func(sp router.MCPServerSpec) error {
						pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer pcancel()
						return opsDB.UpsertMCPServer(pctx, sp)
					},
					func(name string) error {
						pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
						defer pcancel()
						_, err := opsDB.DeleteMCPServer(pctx, name)
						return err
					},
				)
				mcpAccess.SetPersistence(func(agentID, serverName string, allowed bool) error {
					pctx, pcancel := context.WithTimeout(context.Background(), 5*time.Second)
					defer pcancel()
					return opsDB.SetMCPAgentGrant(pctx, agentID, serverName, allowed)
				})
			}
			allowMCPForAgent := func(ctx context.Context, agentID, serverName string) bool {
				if agentID == "" {
					return true
				}
				if opsDB != nil {
					if allowed, configured, err := opsDB.CheckMCPAgentGrant(ctx, agentID, serverName); err == nil && configured {
						return allowed
					}
				}
				if mcpAccess != nil {
					if allowed, configured := mcpAccess.CheckExplicit(agentID, serverName); configured {
						return allowed
					}
				}
				return true
			}
			router.DispatchMCPServersHook = func(engine string) map[string]router.MCPServerSpec {
				cfg := mcpReg.RenderEngineConfig(engine)
				if len(cfg.MCPServers) == 0 {
					return nil
				}
				return cfg.MCPServers
			}
			router.DispatchMCPServersForAgentHook = func(engine, agentID string) map[string]router.MCPServerSpec {
				cfg := mcpReg.RenderEngineConfigWithCheck(engine, agentID, func(aID, serverName string) bool {
					return allowMCPForAgent(context.Background(), aID, serverName)
				})
				if len(cfg.MCPServers) == 0 {
					return nil
				}
				return cfg.MCPServers
			}
			if workItemSvc != nil {
				workItemSvc.SetMCPResolver(func(ctx context.Context, engine, workerName string, factoryDefs map[string]any) map[string]any {
					merged := map[string]any{}
					cfg := mcpReg.RenderEngineConfigWithCheck(engine, workerName, func(aID, serverName string) bool {
						return allowMCPForAgent(ctx, aID, serverName)
					})
					for name, spec := range cfg.MCPServers {
						merged[name] = spec
					}
					// Factory definitions override Gateway SSOT on same name
					// (worker.md > workerDefaults > factory.yaml > Gateway SSOT),
					// still respecting per-agent ACL and Orca #41 tool-restriction guard.
					for name, raw := range factoryDefs {
						if !allowMCPForAgent(ctx, workerName, name) {
							continue
						}
						if m, ok := raw.(map[string]any); ok {
							if hasMCPToolRestriction(m) {
								continue
							}
						}
						merged[name] = raw
					}
					if len(merged) == 0 {
						return nil
					}
					return merged
				})
			}
			router.RegisterMCPRegistryRoutesOnAPI(app.API, mcpReg)
			oauthRelay := router.NewOAuthRelayBroker(5 * time.Minute)
			if opsDB != nil {
				oauthRelay.SetStore(opsDB)
			}
			router.RegisterOAuthRelayRoutesOnAPI(app.App, app.API, oauthRelay)
			var fuEnq queue.Enqueuer
			if q, qerr := queue.New(cfg.RedisAddr); qerr == nil {
				fuEnq = accounts.enqueuer(q)
			}
			fd := &router.FollowupDispatcher{
				OpsDB:     opsDB,
				Followups: followups,
				Runs:      runStore,
				Enqueuer:  fuEnq,
				SteerPub:  pub,
			}
			followupDisp.Store(fd)
			router.FollowupSteerHook = fd.SteerIfActive
			go func() {
				t := time.NewTicker(5 * time.Second)
				defer t.Stop()
				for {
					select {
					case <-mainCtx.Done():
						return
					case <-t.C:
						dctx, dcancel := context.WithTimeout(mainCtx, 15*time.Second)
						fd.DrainPendingTick(dctx)
						dcancel()
					}
				}
			}()
			oauthProxy := router.NewOAuthProxyStore()
			refreshLocker := initD1SecurityWiring()
			releasePolicy := config.NewReleaseAssetPolicy()
			pluginConsent := router.NewPluginConsentStore()
			bootEv := audit.AuthEvent{EventType: "gateway.boot", PrincipalID: "system", Outcome: "ok", Reason: "gatewayd started"}
			authJournal.Record(bootEv)
			if opsDB != nil {
				_ = opsDB.RecordAuthEvent(context.Background(), bootEv)
				retCtx, retCancel := context.WithCancel(context.Background())
				defer retCancel()
				go func() {
					t := time.NewTicker(1 * time.Hour)
					defer t.Stop()
					if del, rerr := opsDB.RunRetentionPrune(retCtx, time.Now().UTC()); rerr == nil {
						log.Printf("aegis-gateway: initial retention prune complete: %v", del)
					}
					curate(retCtx, opsPool, time.Now().UTC())
					for {
						select {
						case <-retCtx.Done():
							return
						case now := <-t.C:
							if del, rerr := opsDB.RunRetentionPrune(retCtx, now); rerr == nil {
								log.Printf("aegis-gateway: scheduled retention prune complete: %v", del)
							}
							curate(retCtx, opsPool, now)
						}
					}
				}()
			}
			router.RegisterSystemWiringRoutes(app.API, router.SystemWiringDeps{
				Followups:         followups,
				Runs:              runStore,
				ApprovalCards:     cardStore,
				AutoPolicy:        autoPolicy,
				MCPAccess:         mcpAccess,
				OAuthProxy:         oauthProxy,
				OAuthRefreshLocker: refreshLocker,
				WebhookHistory:     webhookHist,
				ReleasePolicy:     releasePolicy,
				PluginConsent:     pluginConsent,
				Notifications:     notifyReg,
				OpsDB:             opsDB,
				AuthJournal:       authJournal,
				SkillLibrary:      skillLib,
				Drain:             router.DefaultDrainController,
				NodeRegistry:      reg,
				RouteCache:        cluster.DefaultRouteCache(),
				Ed25519Configured: strings.TrimSpace(os.Getenv("AEGIS_WORKLOAD_JWT_KEY")) != "",
				AccountCandidates: loadConfiguredAccountCandidates(),
				PersonaDir:        filepath.Join("data", "personas"),
				QueueDepthFn:      func() int { return int(lastQueueDepth.Load()) },
				WebhookSecret:     string(sharedSecret("AEGIS_WEBHOOK_SECRET")),
				DecisionClient:    decisionCli,
			})
			anomCtx, anomCancel := context.WithCancel(context.Background())
			defer anomCancel()
			registerAnomalySurface(anomCtx, app.API, reg, selfProt, automationStore, runStore)
			workerUtilityMounted = true
			applySnapshot := func(snap cluster.NonSecretStateSnapshot) {
				for _, sid := range snap.RevokedSessions {
					router.RevokeSessionID(sid)
				}
				for _, pid := range snap.RevokedPrincipals {
					router.SetPrincipalSuspended(pid, true)
				}
			}
			if opsDB != nil {
				if snap, ok, serr := opsDB.LatestStateSnapshot(context.Background()); serr == nil && ok {
					applySnapshot(snap)
					log.Printf("aegis-gateway: loaded non-secret state snapshot from postgres (%d revoked sessions, %d revoked principals)", len(snap.RevokedSessions), len(snap.RevokedPrincipals))
				}
			}
			if snap, serr := cluster.ReadStateSnapshot("data/state_snapshot.json"); serr == nil {
				applySnapshot(snap)
				log.Printf("aegis-gateway: loaded non-secret state snapshot (%d revoked sessions, cutoff=%d)", len(snap.RevokedSessions), snap.CutoffUnix)
			}
			log.Printf("aegis-gateway: telemetry enabled=%v (respects DO_NOT_TRACK)", metrics.TelemetryEnabled(os.Getenv))
			if orphaned, oerr := cluster.SweepOrphanedRuns(runStore, waitingRuns(runStore, time.Now()), 30*time.Minute, time.Now()); oerr != nil {
				log.Printf("aegis-gateway: boot orphan sweep failed: %v", oerr)
			} else if len(orphaned) > 0 {
				metrics.Default.RunsFinished.WithLabelValues("orphaned").Add(float64(len(orphaned)))
				log.Printf("aegis-gateway: boot orphan sweep marked %d stale run(s) orphaned", len(orphaned))
			}
			handler := queue.NewDispatchHandler(disp, watch.publisher(withRunTokens(pub, runTokens, runStore, mcpURL()))).WithAffinity(newNodeAffinity(opsPool), blockUnroutable(workItemSvc)).WithGiveUp(failUnplaced(pub.PublishRaw, runStore)).WithPrincipalGuard(accounts.guard).WithSessionSerializer(sessionSerializer).WithPendingPrompts(pendingPrompts).WithCancelCheck(func(runID string) bool {
				status, ok := runStore.Get(runID)
				return ok && status == cluster.RunCancelled
			}).WithNodeAssignedHook(func(runID, nodeID, engine, model string) {
				if runStore == nil || runID == "" {
					return
				}
				runStore.SetRecord(cluster.RunRecord{
					RunID:  runID,
					NodeID: nodeID,
					Engine: engine,
					Model:  model,
				})
			})
			depts := queue.ParseDeptRoster(os.Getenv("AEGIS_FAIRSHARE_DEPTS"))
			weights := queue.ParseDeptWeights(os.Getenv("AEGIS_FAIRSHARE_WEIGHTS"))
			dispatchSrv = asynq.NewServer(
				redisConnOpt,
				asynq.Config{
					Concurrency: 10,
					Queues:      queue.BuildAsynqQueues(depts, weights),
					IsFailure:   queue.CountsAsFailure,
				},
			)
			mux := asynq.NewServeMux()
			mux.Handle(queue.TypeName, handler)
			if err := dispatchSrv.Start(mux); err != nil {
				log.Printf("aegis-gateway: dispatch worker start failed: %v", err)
				dispatchSrv = nil
			} else {
				log.Printf("aegis-gateway: dispatch worker started (NATS=%s)", redactAddrURL(cfg.NATSURL))
			}
		}
	} else {
		router.RegisterWorkerUtilityRoutes(app.API, filepath.Join("data", "personas"))
		workerUtilityMounted = true
	}
	if !workerUtilityMounted {
		router.RegisterWorkerUtilityRoutes(app.API, filepath.Join("data", "personas"))
	}
	defer func() {
		if dispatchSrv != nil {
			dispatchSrv.Shutdown()
		}
	}()

	if redisConnOpt != nil {
		insp := asynq.NewInspector(redisConnOpt)
		ctrl := cluster.NewStandbyController("cluster", nil)
		go func() {
			defer insp.Close()
			tick := time.NewTicker(30 * time.Second)
			defer tick.Stop()
			for {
				select {
				case <-mainCtx.Done():
					return
				case <-tick.C:
					names, err := insp.Queues()
					if err != nil {
						log.Printf("standby: queues: %v", err)
						continue
					}
					var stats []cluster.QueueStats
					for _, name := range names {
						info, err := insp.GetQueueInfo(name)
						if err != nil {
							continue
						}
						stats = append(stats, cluster.QueueStats{Name: name, Pending: info.Pending, Retry: info.Retry})
					}
					depth := cluster.SlowQueueDepth(stats)
					lastQueueDepth.Store(int64(depth))
					sig := ctrl.Tick(depth, nil)
					cluster.ApplyStandbyByLabel(reg, sig)
					if sig.Event == "" || dispatchPub == nil {
						continue
					}
					for _, n := range reg.Online() {
						payload, _ := json.Marshal(map[string]bool{"active": n.Active})
						if err := dispatchPub.PublishRaw(cluster.StandbySubject(n.NodeID), payload); err != nil {
							log.Printf("standby: nats %s: %v", n.NodeID, err)
						}
					}
				}
			}
		}()
	}

	registerMetricsRoute(app.App, os.Getenv(metricsTokenEnv))

	// Build the ListenConfig. When mTLS is configured, install a
	// GetCertificate callback that delegates to the live CertLoader snapshot,
	// so cert rotation takes effect without restarting the listener. The
	// listener itself is created once and serves whichever cert is current.
	listenCfg := fiber.ListenConfig{DisableStartupMessage: true}
	var certLoader *tlspkg.CertLoader
	if cfg.TLSCertFile != "" && cfg.TLSKeyFile != "" {
		loader, err := tlspkg.NewCertLoader(cfg.TLSCertFile, cfg.TLSKeyFile, tlspkg.RefreshInterval)
		if err != nil {
			log.Fatalf("aegis-gateway: TLS init: %v", err)
		}
		certLoader = loader
		clientCAs, err := tlspkg.LoadClientCAs(cfg.TLSClientCAFile)
		if err != nil {
			log.Fatalf("aegis-gateway: %v", err)
		}
		listenCfg.TLSConfig = &tls.Config{
			MinVersion: tls.VersionTLS12,
			GetCertificate: func(_ *tls.ClientHelloInfo) (*tls.Certificate, error) {
				snap, err := loader.Snapshot()
				if err != nil {
					return nil, err
				}
				return &snap.Cert, nil
			},
		}
		tlspkg.VerifyClients(listenCfg.TLSConfig, clientCAs)
		log.Printf("aegis-gateway: TLS enabled cert=%s key=%s node_client_certs=%v", cfg.TLSCertFile, cfg.TLSKeyFile, clientCAs != nil)
	} else if cfg.TLSClientCAFile != "" {
		log.Fatalf("aegis-gateway: AEGIS_TLS_CLIENT_CA_FILE needs AEGIS_TLS_CERT_FILE and AEGIS_TLS_KEY_FILE: without TLS no node certificate can be checked")
	} else {
		log.Printf("aegis-gateway: TLS not configured (AEGIS_TLS_CERT_FILE / AEGIS_TLS_KEY_FILE unset); serving plain HTTP — dev mode only")
	}

	// Graceful shutdown on SIGINT/SIGTERM. Stops the CertLoader refresh loop
	// after the listener exits.
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	// P1-F5: cancel the worker's context on shutdown so its run()
	// goroutine exits on SIGTERM (was context.Background which never
	// cancels, so the worker outlived the gateway indefinitely).
	defer mainStop()
	if certLoader != nil {
		defer func() { _ = certLoader.Close() }()
	}

	errCh := make(chan error, 1)
	go func() {
		log.Printf("aegis-gateway listening on %s (NATS=%s, Redis=%s)", cfg.HTTPAddr, redactAddrURL(cfg.NATSURL), redactAddrURL(cfg.RedisAddr))
		errCh <- app.Listen(cfg.HTTPAddr, listenCfg)
	}()

	var quitCoord cluster.QuitCoordinator
	runShutdownDrain := func() {
		if !quitCoord.Begin() {
			return
		}
		router.DefaultDrainController.Start("gateway_shutdown", time.Now().UTC())
		sessions, principals := router.SnapshotRevokedIDs()
		snap := cluster.NonSecretStateSnapshot{
			WrittenAt:         time.Now().UTC(),
			RevokedSessions:   sessions,
			RevokedPrincipals: principals,
			CutoffUnix:        time.Now().Unix(),
		}
		_ = cluster.WriteStateSnapshot("data/state_snapshot.json", snap)
		if opsDB != nil {
			sctx, scancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = opsDB.SaveStateSnapshot(sctx, snap)
			scancel()
		}
		waveSize, waves := router.DrainActiveTunnelsWave(router.DefaultIngressDrainPerSec)
		if waves > 0 {
			log.Printf("aegis-gateway: shutdown drain plan: waveSize=%d waves=%d (close=%d)", waveSize, waves, router.WSCloseServiceRestart)
		}
		if statusWebhookNotifier != nil {
			wctx, wcancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = statusWebhookNotifier.SendStatusWebhook(wctx, "cluster", "gatewayd", "draining", "gateway shutdown")
			wcancel()
		}
		router.DefaultDrainController.MarkComplete()
	}
	defer runShutdownDrain()

	select {
	case <-ctx.Done():
		log.Print("aegis-gateway: shutdown signal received")
	case err := <-errCh:
		if err != nil {
			log.Fatalf("aegis-gateway: listen error: %v", err)
		}
	}

	// Drain active node tunnels and persist non-secret state snapshot BEFORE
	// app.Shutdown() tears down the HTTP/WebSocket listener.
	runShutdownDrain()

	if err := app.Shutdown(); err != nil {
		log.Printf("aegis-gateway: shutdown error: %v", err)
	}
}

func hasMCPToolRestriction(m map[string]any) bool {
	for _, key := range []string{"tool_allowlist", "tool_denylist", "toolAllowlist", "toolDenylist"} {
		if raw, ok := m[key]; ok {
			switch v := raw.(type) {
			case []string:
				if len(v) > 0 {
					return true
				}
			case []any:
				if len(v) > 0 {
					return true
				}
			}
		}
	}
	return false
}
