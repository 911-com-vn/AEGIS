package router

import (
	"fmt"
	"os"

	"gopkg.in/yaml.v3"
)

// InterceptorPolicy is the single source of truth for interceptor
// configuration (F12 D7), loaded from aegis_interceptors.yaml and
// distributed to every node on connect via NATS
// aegis.v1.<ws>.interceptor.policy.
type InterceptorPolicy struct {
	Version int        `yaml:"version"`
	Hooks   []HookSpec `yaml:"hooks"`
}

// HookSpec declares one interceptor hook. Hook is a vetted id (NEVER a
// free-form command string — the explicit anti-principle in ADR-0003);
// the node resolves it against its allowlist and drops unknown ids.
type HookSpec struct {
	ID         string   `yaml:"id"`
	Event      string   `yaml:"event"` // PreToolUse | PostToolUse | RunEnd | ...
	Hook       string   `yaml:"hook"`  // vetted id, never command:
	Args       []string `yaml:"args,omitempty"`
	Workspaces []string `yaml:"workspaces,omitempty"`
}

// LoadInterceptorPolicy reads and validates a policy YAML file.
func LoadInterceptorPolicy(path string) (*InterceptorPolicy, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read interceptor policy: %w", err)
	}
	var p InterceptorPolicy
	if err := yaml.Unmarshal(raw, &p); err != nil {
		return nil, fmt.Errorf("parse interceptor policy: %w", err)
	}
	if p.Version < 1 {
		return nil, fmt.Errorf("interceptor policy version must be >= 1, got %d", p.Version)
	}
	for i, h := range p.Hooks {
		if h.ID == "" || h.Event == "" || h.Hook == "" {
			return nil, fmt.Errorf("interceptor policy hook[%d] requires id, event, hook", i)
		}
	}
	return &p, nil
}
