package main

import (
	"log"

	"github.com/aegis/aegis/internal/decision"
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
