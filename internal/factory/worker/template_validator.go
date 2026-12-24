package worker

import "fmt"

// F17-Δ15 #200: Validate agent-template and custom-provider specs before dispatch.

type CustomProviderSpec struct {
	ID      string `json:"id"`
	BaseURL string `json:"base_url"`
	Engine  string `json:"engine"`
}

func ValidateCustomProviderSpec(s CustomProviderSpec) error {
	if s.ID == "" || s.Engine == "" {
		return fmt.Errorf("custom provider requires id and engine")
	}
	if s.BaseURL != "" && len(s.BaseURL) < 8 {
		return fmt.Errorf("invalid base_url %q", s.BaseURL)
	}
	return nil
}
