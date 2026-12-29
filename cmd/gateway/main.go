// Package gateway is the AEGIS Gateway library.
//
// The Gateway binary is built incrementally across F2. This package declares
// `package gateway` so unit tests can import it directly (Go forbids importing
// `main` packages). The runnable entrypoint lives in cmd/gatewayd/ and is a
// thin wrapper around this library.
//
// Responsibilities (built incrementally across F2):
//  1. HTTP API + SSE stream (this task)
//  2. Asynq queue + fair-share (Task 4, 5)
//  3. Node registry + dispatcher (Task 6)
//  4. Idempotency (Task 10)
//  5. NATS subscriber + fan-out (Task 11)
//  6. Headless endpoints (Task 12)
//  7. MCP server surface (Task 13)
//  8. Metrics (Task 14)
package gateway

import (
	"context"
	"log"
	"os"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/budget"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/config"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/aegis/aegis/internal/idempotency"
	"github.com/aegis/aegis/internal/knowledge"
	"github.com/aegis/aegis/internal/queue"
	"github.com/aegis/aegis/internal/router"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/recover"
)

// App is the Gateway HTTP application. Wrapping it in a struct lets tests
// construct a minimal app without spinning up queues/NATS.
type App struct {
	*fiber.App
	cfg          config.Config
	natsConsumer *NatsConsumer
	// IDP is the identity provider, exposed so the binary can guard
	// non-API routes (e.g. /status) with the same auth middleware (S3).
	IDP auth.IdentityProvider
	// API is the single /api/v1 group (see router.NewAPIGroup): bearer auth +
	// audit + workspace attribution, attached once. Exposed so the binary can
	// mount extra /api/v1 routes on the same authenticated, audited surface
	// instead of building a second group. Nil in HealthOnly mode.
	API fiber.Router
	// RunStore tracks per-run status and task attribution for GET /runs/:id
	// and GET /api/v1/tasks/:id. Written by the NATS consumer on run events.
	// Postgres-backed when a DSN is configured, in-process otherwise.
	RunStore cluster.RunStore
	// MCPRegistry holds the gateway's registered MCP tools (F6, factory,
	// work items, F20, F21) so discovery routes search the live catalog.
	MCPRegistry *router.MCPRegistry
	// Hub fans run events out to SSE clients. Nil in HealthOnly mode.
	Hub *stream.Hub
}

// Config is a subset of config.Config that NewApp reads.
// Tests use this to construct a minimal app without touching env vars.
type Config struct {
	HTTPAddr        string
	NATSURL         string
	RedisAddr       string
	WorkspaceMount  string
	ShutdownTimeout time.Duration
	HealthOnly      bool
	OIDCIssuer      string
	OIDCAudience    string
	// AuditLedger is the append-only audit log backend. When nil, a
	// no-op in-memory stub is used; F3 production wires the real
	// PostgreSQL ledger via audit.NewPostgresLedger.
	AuditLedger audit.Ledger
	// TLSCertFile / TLSKeyFile enable mTLS via the configured cert loader.
	// Currently informational on this struct; cmd/gatewayd is responsible
	// for building the actual *tls.Config and calling Listen with it.
	TLSCertFile string
	TLSKeyFile  string

	// F5 approval deps (optional). When ApprovalNotifier/ApprovalIdem/
	// ApprovalRouting are all set, the gateway uses the F5 variant of
	// the approval endpoints which integrates routing + notifier +
	// idempotency on create. When nil, F4 baseline is used.
	ApprovalNotifier approval.Notifier
	ApprovalIdem     approval.IdempotencyStore
	ApprovalRouting  *approval.RoutingConfig
	// RunKeys keeps the idempotency keys of runs. Nil keeps them in this process.
	RunKeys idempotency.RunKeys
	// ApprovalStore is required when F5 deps are configured; nil falls back to F4.
	ApprovalStore router.ApprovalStore
	// ApprovalDeciders are the external systems allowed to decide approvals
	// (POST /api/v1/webhooks/approvals/:decider_id). Empty means the route
	// is not mounted.
	ApprovalDeciders map[string]approval.ExternalDecider

	// MCPPolicy is the declarative permission policy (arch 10.5) applied to
	// every POST /mcp/tools/:name. nil means approval.DefaultPolicyConfig.
	MCPPolicy *approval.PolicyConfig
	// RunTokens lets agents inside runs call the MCP tools as their run. nil
	// accepts only the identity provider's tokens.
	RunTokens *router.RunTokens

	// AutomationStore (F13 v1) enables the interval-automation surface:
	// POST/GET/PATCH/fire on /api/v1/automations. nil = not mounted. The
	// v1 store is in-process; the Postgres store lands in the F13 full pass.
	AutomationStore automation.AutomationStore
	// AutomationLocker (F13 full pass) - cross-process occurrence lock;
	// nil = single-instance dev (no other gateway can double-fire).
	AutomationLocker automation.OccurrenceLocker

	// FactoryStore and FactoryGit (F15) enable the factory definition surface:
	// 7 /api/v1/factories... routes + 2 read-only MCP tools. nil = not mounted.
	FactoryStore  router.FactoryStore
	FactoryGit    router.FactoryGitFetcher
	FactoryDigest router.FactoryDigestSource

	// WorkItemService (F16) enables /api/v1/factories/:id/work-items,
	// /api/v1/work-items/... and the 4 work item MCP tools. nil = not mounted.
	WorkItemService *workitem.Service
	// WorkerService (F17) provides the WorkerResolver seam for F16 and
	// GET /api/v1/workers when FactoryStore is also configured.
	WorkerService *worker.Service
	// FactoryPlanner serves factory dry runs; nil leaves the route unmounted.
	FactoryPlanner router.FactoryPlanner
	// F18–F20 route dependencies. All nil when the corresponding Postgres
	// stores are unavailable, so nothing mounts in dev.
	EvalDeps               *router.EvalDeps
	IntegrationWebhookDeps *router.WebhookDeps
	IntegrationDeps        *router.FactoryIntegrationDeps
	F20Deps                *router.F20Deps
	F21Deps                *router.F21Deps

	// TaskBudget is the per-task spend ceiling. When nil, dispatch accepts a
	// budget in the request but has nowhere to record it, and no run is ever
	// charged.
	TaskBudget budget.TaskBudget
	// RunObserver sees every run event off the wire. This is where the budget
	// is charged (budget.NewRunAccountant). Nil disables accounting.
	RunObserver budget.RunObserver

	// RunStore is the durable run-state backend. When nil, NewApp falls back to
	// an in-process map, which means the task tree does not survive a restart.
	RunStore cluster.RunStore
}

// NewApp constructs the Gateway HTTP application.
// In HealthOnly mode (used by unit tests), only /healthz is registered.
// Full business routes are wired in later tasks.
func NewApp(cfg Config) *App {
	cfgAny := config.Config{
		HTTPAddr:        orDefault(cfg.HTTPAddr, ":8443"),
		NATSURL:         orDefault(cfg.NATSURL, "nats://localhost:4222"),
		RedisAddr:       orDefault(cfg.RedisAddr, "localhost:6379"),
		WorkspaceMount:  orDefault(cfg.WorkspaceMount, "/var/data/workspaces:/app/workspaces"),
		ShutdownTimeout: cfg.ShutdownTimeout,
		HealthOnly:      cfg.HealthOnly,
	}
	app := fiber.New(fiber.Config{
		// Handlers keep route parameters and headers in stores and maps. Without
		// this, the next request on the connection overwrites them.
		Immutable: true,
		AppName:      "aegis-gateway",
		ReadTimeout:  60 * time.Second,
		WriteTimeout: 0,            // SSE streams; no write timeout
		BodyLimit:    10 << 20,     // F15: allow 8 MiB definition trees + JSON envelope
	})
	app.Use(recover.New())
	// F3.2 S2: CORS is deny-by-default; the console is same-origin.
	auth.CORS(app, auth.ParseCORSOrigins(os.Getenv(auth.CORSOriginsEnv)))

	// /healthz — anonymous per arch §20.2 S3
	app.Get("/healthz", func(c fiber.Ctx) error {
		return c.SendString("ok")
	})

	gatewayApp := &App{App: app, cfg: cfgAny}
	if !cfgAny.HealthOnly {
		hub := newRunHub(cfg.RedisAddr)
		gatewayApp.Hub = hub
		// The deployment decides which store is live: cmd/gatewayd builds the
		// Postgres one when AEGIS_PG_DSN is set. Falling back to an in-process
		// map here is dev-only behaviour, and the binary says so out loud.
		runStore := cfg.RunStore
		if runStore == nil {
			runStore = cluster.NewRunStateStore()
		}
		gatewayApp.RunStore = runStore
		idem := cfg.RunKeys
		if idem == nil {
			idem = idempotency.NewInMemoryStore(24 * time.Hour)
		}
		sched, err := queue.New(cfgAny.RedisAddr)
		if err != nil {
			log.Printf("aegis-gateway: queue init failed: %v (dispatch will return 503)", err)
			sched = nil
		}

		// F3: build IdentityProvider.
		//
		// P0-F3-OIDC fix: the prior code silently fell back to a mock
		// provider keyed with the in-repo string
		// "dev-only-do-not-use-in-prod-32b!" whenever discovery failed.
		// Any token HMAC'd with that key passed auth.RequireBearer and
		// the admin gate (per C2). That fail-open path is forbidden in
		// production: a real OIDC issuer MUST be configured AND
		// discovery MUST succeed. The only way to opt out is the
		// explicit dev-only knob AEGIS_DEV_AUTH=1.
		var idp auth.IdentityProvider
		devAuth := os.Getenv("AEGIS_DEV_AUTH") == "1"
		if cfg.OIDCIssuer == "" {
			if !devAuth {
				log.Fatalf("aegis-gateway: OIDC issuer is empty and AEGIS_DEV_AUTH!=1 — refusing to start with a mock provider (P0-F3-OIDC)")
			}
			log.Printf("aegis-gateway: AEGIS_DEV_AUTH=1 — using mock provider (dev only; do NOT use in production)")
			idp = auth.NewMockProvider([]byte("dev-only-do-not-use-in-prod-32b!"), cfg.OIDCIssuer, cfg.OIDCAudience)
		} else {
			real, err := auth.NewKeycloakProvider(context.Background(), cfg.OIDCIssuer, cfg.OIDCAudience)
			if err != nil {
				if !devAuth {
					log.Fatalf("aegis-gateway: OIDC discovery failed for %s: %v — refusing to fall back to mock (P0-F3-OIDC). Set AEGIS_DEV_AUTH=1 to override for dev only.", cfg.OIDCIssuer, err)
				}
				log.Printf("aegis-gateway: AEGIS_DEV_AUTH=1 — OIDC discovery failed (%v), using mock provider (dev only)", err)
				idp = auth.NewMockProvider([]byte("dev-only-do-not-use-in-prod-32b!"), cfg.OIDCIssuer, cfg.OIDCAudience)
			} else {
				idp = real
			}
		}
		gatewayApp.IDP = idp
		if devAuth {
			if mockIDP, ok := idp.(*auth.MockProvider); ok {
				router.RegisterDevAuthRoutes(app, mockIDP)
			}
		}

		// F3: audit ledger. Real PostgreSQL backend wired in production via
		// cfg.AuditLedger; otherwise a no-op stub so RecordMiddleware's
		// Append call never panics on a nil interface.
		ledger := cfg.AuditLedger
		if ledger == nil {
			ledger = audit.NoopLedger{}
		}

		// F5-Δ1 decision webhook: also signature-authenticated, and ahead of
		// F19, whose :source/:connection_id route would otherwise match it.
		if cfg.ApprovalStore != nil && len(cfg.ApprovalDeciders) > 0 {
			router.RegisterApprovalDecisionWebhook(app, cfg.ApprovalDeciders, cfg.ApprovalStore, ledger)
		}

		// F19 webhook ingress authenticates by signature, not bearer token, so
		// it must be registered before the group below: Fiber runs the group's
		// middleware for every /api/v1 route registered after it.
		if cfg.IntegrationWebhookDeps != nil {
			router.RegisterFactoryWebhookRoutes(app, *cfg.IntegrationWebhookDeps)
		}

		// The single /api/v1 group (R1): created once here and handed to every
		// Register*Routes call below, so auth + audit run exactly once per
		// request instead of once per feature group.
		api := router.NewAPIGroup(app, idp, ledger)
		gatewayApp.API = api

		var enq queue.Enqueuer
		if sched != nil {
			enq = sched
		}
		prov := knowledge.NewFromEnv()

		// F5 approval deps — wired when any of the F5 fields are supplied.
		// nil ApprovalStore keeps the F4 baseline; non-nil switches to F5.
		var approvalDeps *router.ApprovalDeps
		if cfg.ApprovalStore != nil {
			approvalDeps = &router.ApprovalDeps{
				Store:           cfg.ApprovalStore,
				Idem:            cfg.ApprovalIdem,
				Notifier:        cfg.ApprovalNotifier,
				Routing:         cfg.ApprovalRouting,
				RunStore:        runStore,
			}
		}

		router.RegisterRoutes(app, api, hub, enq, idem, idp, ledger, nil, prov, approvalDeps, cfg.TaskBudget, runStore)

		// Wire MCP WebSocket surface (Task 11).
		mcpIDP := cfg.RunTokens.Provider(idp)
		router.RegisterMCPRoutes(app, hub, mcpIDP, nil)
		// F13 v1: automation routes (only when a store is wired).
		if cfg.AutomationStore != nil {
			router.RegisterAutomationRoutes(api, ledger, cfg.AutomationStore, enq, cfg.AutomationLocker)
		}
		// F15 v1: factory definition routes (auth + audit group attached before routes).
		if cfg.FactoryStore != nil {
			var materializer router.FactoryAutomationMaterializer
			if cfg.IntegrationDeps != nil {
				if ms, ok := cfg.IntegrationDeps.Automations.(automation.MaterializeStore); ok {
					materializer = router.NewAutomationMaterializer(ms)
				}
			}
			router.RegisterFactoryRoutesWithMaterializer(api, ledger, cfg.FactoryStore, cfg.FactoryGit, materializer)
			router.RegisterFactoryTemplateRoutes(api, cfg.FactoryStore, cfg.FactoryPlanner)
			if cfg.FactoryDigest != nil {
				router.RegisterFactoryDigestRoutes(api, cfg.FactoryStore, cfg.FactoryDigest)
			}
		}
		// F16: work item routes + state driver.
		if cfg.WorkItemService != nil {
			if cfg.WorkerService != nil {
				cfg.WorkItemService.SetResolver(cfg.WorkerService)
			}
			router.RegisterWorkItemRoutes(api, cfg.WorkItemService, gatewayApp.RunStore)
		}
		// F17: read-only effective worker view.
		if cfg.WorkerService != nil && cfg.FactoryStore != nil {
			router.RegisterWorkerRoutes(api, cfg.FactoryStore)
		}
		// F18: scorers + benchmarks (auth + audit + workspace scoping, R23–R25).
		if cfg.EvalDeps != nil {
			router.RegisterEvalRoutes(api, ledger, *cfg.EvalDeps)
		}
		// F19: factory automations/integrations.
		if cfg.IntegrationDeps != nil {
			router.RegisterFactoryIntegrationRoutes(api, ledger, *cfg.IntegrationDeps)
		}
		// F20: self-improvement, metrics and artifacts + approval decision hooks.
		if cfg.F20Deps != nil {
			router.F20ApprovalDeps = cfg.F20Deps
			router.RegisterF20Routes(api, ledger, *cfg.F20Deps)
		}
		// F21: workspace business systems (3-tier connections, dynamic DB,
		// backups, outbound webhooks, security scans, preview proxy, R33–R35).
		if cfg.F21Deps != nil {
			router.RegisterWorkspaceF21Routes(app, api, idp, ledger, *cfg.F21Deps)
		}

		// F6: HTTP MCP tool surface. The core run tools share the REST routes'
		// stores, so a run started by either is visible to both.
		mcpReg := router.NewF6MCPRegistry(router.RunTools{
			Service: &router.RunService{
				Runs: runStore, Queue: enq, Idem: idem, Ledger: ledger,
				Knowledge: prov, Budget: cfg.TaskBudget,
			},
			Hub:    hub,
			Cycles: newCycleDetector(cfg.RedisAddr),
		})
		gatewayApp.MCPRegistry = mcpReg
		if cfg.FactoryStore != nil {
			router.RegisterFactoryMCPTools(mcpReg, cfg.FactoryStore, cfg.FactoryGit)
		}
		if cfg.WorkItemService != nil {
			router.RegisterWorkItemMCPTools(mcpReg, cfg.WorkItemService)
		}
		// F20: read-only metrics + improvement list MCP tools (R13 PolicyGate).
		if cfg.F20Deps != nil {
			router.RegisterF20MCPTools(mcpReg, *cfg.F20Deps)
		}
		if cfg.F21Deps != nil {
			router.RegisterF21MCPTools(mcpReg, *cfg.F21Deps)
		}
		policy := cfg.MCPPolicy
		if policy == nil {
			policy = approval.DefaultPolicyConfig()
		}
		router.RegisterMCPToolRoutesWithPolicy(app, mcpIDP, mcpReg, router.NewPolicyGate(policy, cfg.ApprovalStore, ledger, cfg.ApprovalNotifier))

		// Wire NATS subscription consumer (Task 8). Keep the consumer on App so
		// it remains live after NewApp returns and can be closed on shutdown.
		if cfgAny.NATSURL != "" {
			cons, err := StartNatsConsumer(cfgAny.NATSURL, hub, runStore, cfg.RunObserver)
			if err != nil {
				log.Printf("aegis-gateway: NATS consumer failed to start: %v (continuing without it)", err)
			} else {
				gatewayApp.natsConsumer = cons
			}
		}
	}

	return gatewayApp
}

// newCycleDetector counts repeated delegations across gateways when Redis is there.
func newCycleDetector(redisAddr string) budget.CycleDetector {
	if redisAddr == "" {
		return budget.NewInMemoryCycleDetector()
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d, err := budget.NewRedisCycleDetector(ctx, redisAddr)
	if err != nil {
		log.Printf("aegis-gateway: WARNING repeated delegations are counted by this gateway alone: %v", err)
		return budget.NewInMemoryCycleDetector()
	}
	return d
}

// Listen starts the HTTP/HTTPS server on the given address.
//
// Fiber v3 exposes startup-message + TLS configuration on ListenConfig, so
// keep it here rather than in fiber.Config. The optional ListenConfig is
// merged with safe defaults (DisableStartupMessage=true); the caller can
// supply TLSConfig to enable mTLS (production) or omit it for plain HTTP
// (dev mode).
func (a *App) Listen(addr string, cfg ...fiber.ListenConfig) error {
	base := fiber.ListenConfig{DisableStartupMessage: true}
	if len(cfg) > 0 {
		c := cfg[0]
		c.DisableStartupMessage = true // always silent; callers cannot override
		base = c
	}
	return a.App.Listen(addr, base)
}

// Shutdown gracefully stops the server, waiting up to ShutdownTimeout
// for in-flight requests to complete.
func (a *App) Shutdown() error {
	if a.natsConsumer != nil {
		a.natsConsumer.Close()
	}
	if a.Hub != nil {
		defer a.Hub.Shutdown()
	}
	if a.cfg.ShutdownTimeout <= 0 {
		return a.App.Shutdown()
	}
	ctx, cancel := context.WithTimeout(context.Background(), a.cfg.ShutdownTimeout)
	defer cancel()
	return a.App.ShutdownWithContext(ctx)
}

func orDefault(v, def string) string {
	if v == "" {
		return def
	}
	return v
}
