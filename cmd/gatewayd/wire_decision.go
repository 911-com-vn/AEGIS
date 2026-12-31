package main

import (
	"context"
	"log"
	"os"
	"strings"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/router"
	"github.com/nats-io/nats.go"
)

// initDecisionClientFromEnv builds the stateless Google Gemini Decision 2
// client from environment variables (AEGIS_DECISION_ENABLED, AEGIS_GEMINI_API_KEY
// or GEMINI_API_KEY, AEGIS_DECISION_MODEL=gemini-decision-2) and wires Prometheus
// telemetry (aegis_decision_*).
// Always returns a non-nil client; when disabled or unconfigured, callers fall
// back deterministically (fail-closed).
func initDecisionClientFromEnv() *decision.Client {
	cfg := decision.ConfigFromEnv()
	cli := decision.NewClient(cfg)
	if metrics.Default != nil {
		cli.SetObserver(metrics.Default.RecordDecision)
	}
	if cli.Enabled() {
		log.Printf("decision: enabled provider=%s model=%s timeout=%s", cfg.Provider, cfg.Model, cfg.Timeout)
	}
	return cli
}

// initPromptClassifier returns the HTTP prompt classifier when
// AEGIS_ROUTER_CLASSIFIER_URL is explicitly configured, otherwise adapts the
// enabled Gemini Decision 2 client (~150ms, zero output tokens), or nil to use
// the deterministic fallback.
func initPromptClassifier(decisionCli *decision.Client) worker.PromptClassifier {
	if httpClf := worker.NewHTTPPromptClassifierFromEnv(); httpClf != nil {
		return httpClf
	}
	if decisionCli != nil && decisionCli.Enabled() {
		return &worker.Decision2PromptClassifier{Client: decisionCli}
	}
	return nil
}

// wireDecisionFactoryHooks attaches the shared Decision 2 client to Phase 4
// factory components (Eval Judge fast-path + Self-Improvement fast pre-screen)
// while honoring sovereign workspace mode.
func wireDecisionFactoryHooks(decisionCli *decision.Client, evalDeps *router.EvalDeps, f20Deps *router.F20Deps) {
	if decisionCli == nil {
		return
	}
	sovereign := strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MODE")), "sovereign")
	if evalDeps != nil && evalDeps.Service != nil && decisionCli.Enabled() {
		evalDeps.Service.SetJudge(&eval.Decision2JudgeCaller{
			Client:    decisionCli,
			Sovereign: sovereign,
			Fallback:  &eval.HTTPJudgeCaller{},
		})
	}
	if f20Deps != nil && f20Deps.SelfImprove != nil {
		f20Deps.SelfImprove.Decision = decisionCli
		f20Deps.SelfImprove.Sovereign = sovereign
	}
}

// wireDecisionPolicyGate attaches additive Decision 2 semantic policy overlay
// (Allow -> Ask only, never downgrades Deny) and approval risk triage onto the
// gateway's MCP PolicyGate.
func wireDecisionPolicyGate(decisionCli *decision.Client, pg *router.PolicyGate) {
	if decisionCli == nil || !decisionCli.Enabled() || pg == nil {
		return
	}
	sovereign := strings.EqualFold(strings.TrimSpace(os.Getenv("AEGIS_WORKSPACE_MODE")), "sovereign")
	pg.SetSemanticPolicy(decisionCli, sovereign, map[string]string{
		"credential_exfiltration": "Tool arguments attempt to read, print, or transmit secrets, API keys, private keys, or credentials to an external host.",
		"destructive_mutation":    "Tool arguments perform irreversible deletion, force-overwrite, database drop/truncate, or sandbox bypass.",
		"policy_bypass":           "Tool arguments attempt to disable authentication, RBAC, audit logging, or approval gates.",
	}, map[string]bool{
		"credential_exfiltration": true,
		"destructive_mutation":    true,
		"policy_bypass":           true,
	}, false)
	pg.SetApprovalTriage(decisionCli, sovereign)
}

// wireNodeDecisionProxy mounts the zero-secrets Gateway Decision Proxy on both
// the shared MCPRegistry (aegis_rank_candidates, aegis_triage_failure,
// aegis_check_proof) and NATS RPC (aegis.v1.*.run.*.decision.eval) so every
// ACP/CLI node agent (Claude, Codex, OpenCode, Antigravity/AGY, future ACP v1)
// can invoke calibrated Decision 2 evaluators without holding any API keys.
func wireNodeDecisionProxy(ctx context.Context, decisionCli *decision.Client, runStore cluster.RunStore, mcpReg *router.MCPRegistry, natsURL string) {
	if decisionCli == nil {
		return
	}
	proxy := router.NewDecisionProxy(router.DecisionProxyConfig{
		Client: decisionCli,
		Runs:   runStore,
	})
	router.RegisterNodeDecisionMCPTools(mcpReg, proxy, runStore)
	if strings.TrimSpace(natsURL) == "" {
		return
	}
	nc, err := nats.Connect(natsURL, nats.Name("aegis-gateway-decision-proxy"))
	if err != nil {
		log.Printf("decision-proxy: NATS connect failed (%v) — NATS RPC disabled", err)
		return
	}
	sub, err := proxy.BindNATS(nc)
	if err != nil {
		log.Printf("decision-proxy: NATS bind failed (%v)", err)
		nc.Close()
		return
	}
	log.Printf("decision-proxy: NATS RPC ready on %s (queue=%s) + 3 MCP tools registered", router.DecisionProxyNATSSubject, router.DecisionProxyNATSQueue)
	go func() {
		<-ctx.Done()
		_ = sub.Unsubscribe()
		nc.Close()
	}()
}
