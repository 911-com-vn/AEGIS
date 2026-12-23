package budget

import "strings"

// F17-Δ5 #14: Centralized Model Pricing Catalog (OpenBot usage-pricing.ts)
// and low-cost background-tier model selection.

type ModelPrice struct {
	InputPer1M  float64 `json:"input_per_1m"`
	OutputPer1M float64 `json:"output_per_1m"`
	Tier        string  `json:"tier"` // background | standard | frontier
}

var DefaultModelCatalog = map[string]ModelPrice{
	"haiku":                           {InputPer1M: 0.80, OutputPer1M: 4.00, Tier: "background"},
	"sonnet":                          {InputPer1M: 3.00, OutputPer1M: 15.00, Tier: "standard"},
	"opus":                            {InputPer1M: 15.00, OutputPer1M: 75.00, Tier: "frontier"},
	"gpt-5.3-codex":                   {InputPer1M: 2.00, OutputPer1M: 8.00, Tier: "standard"},
	"gpt-5.4":                         {InputPer1M: 2.50, OutputPer1M: 10.00, Tier: "frontier"},
	"gemini-4-neon-low":               {InputPer1M: 0.50, OutputPer1M: 2.00, Tier: "background"},
	"gemini-4-neon-high":              {InputPer1M: 1.50, OutputPer1M: 6.00, Tier: "standard"},
	"opencode-go/deepseek-v4.1-flash": {InputPer1M: 0.15, OutputPer1M: 0.60, Tier: "background"},
}

var backgroundModelByEngine = map[string]string{
	"claude":   "haiku",
	"agy":      "gemini-4-neon-low",
	"opencode": "opencode-go/deepseek-v4.1-flash",
	"codex":    "gpt-5.3-codex",
}

func EstimateCostUSD(model string, inputTokens, outputTokens int) (float64, bool) {
	key := strings.ToLower(strings.TrimSpace(model))
	p, ok := DefaultModelCatalog[key]
	if !ok {
		return 0, false
	}
	cost := (float64(inputTokens)/1_000_000.0)*p.InputPer1M + (float64(outputTokens)/1_000_000.0)*p.OutputPer1M
	return cost, true
}

func PickBackgroundModel(engine string) string {
	if m, ok := backgroundModelByEngine[strings.ToLower(strings.TrimSpace(engine))]; ok {
		return m
	}
	return "haiku"
}
