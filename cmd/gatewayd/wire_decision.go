package main

import (
	"log"

	"github.com/aegis/aegis/internal/decision"
	"github.com/aegis/aegis/internal/factory/worker"
)

// initDecisionClientFromEnv builds the stateless Google Gemini Decision 2
// client from environment variables (AEGIS_DECISION_ENABLED, AEGIS_GEMINI_API_KEY
// or GEMINI_API_KEY, AEGIS_DECISION_MODEL=gemini-decision-2).
// Always returns a non-nil client; when disabled or unconfigured, callers fall
// back deterministically (fail-closed).
func initDecisionClientFromEnv() *decision.Client {
	cfg := decision.ConfigFromEnv()
	cli := decision.NewClient(cfg)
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
