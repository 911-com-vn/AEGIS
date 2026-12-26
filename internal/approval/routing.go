// Package approval provides the approval HITL workflow (F5).
package approval

import (
    "fmt"
    "os"

    "gopkg.in/yaml.v3"
)

// Route is one workspace's approval routing.
type Route struct {
    WorkspaceID string   `yaml:"workspace_id"`
    Approvers   []string `yaml:"approvers"`
    OnCall      string   `yaml:"on_call"`
    WebhookURL  string   `yaml:"webhook_url,omitempty"`
    SigningKey  string   `yaml:"signing_key,omitempty"`

    ExternalDeciders []ExternalDecider `yaml:"external_deciders,omitempty"`
}

// RoutingConfig is the parsed aegis_routing.yaml.
type RoutingConfig struct {
    Routes []Route `yaml:"routes"`
}

// WebhookURLs returns a workspace -> url map for all routes that have
// non-empty WebhookURL. Used by the webhook notifier (Task 3).
func (c *RoutingConfig) WebhookURLs() map[string]string {
    m := map[string]string{}
    for _, r := range c.Routes {
        if r.WebhookURL != "" {
            m[r.WorkspaceID] = r.WebhookURL
        }
    }
    return m
}

// SigningKeys returns a workspace -> key map for all routes with
// non-empty SigningKey. Used by the webhook receiver (Task 5) and
// the webhook signer (Task 3).
func (c *RoutingConfig) SigningKeys() map[string][]byte {
    m := map[string][]byte{}
    for _, r := range c.Routes {
        if r.SigningKey != "" {
            m[r.WorkspaceID] = []byte(r.SigningKey)
        }
    }
    return m
}

// Lookup returns the Route for a workspace, or nil if not configured.
func (c *RoutingConfig) Lookup(workspaceID string) *Route {
    for i := range c.Routes {
        if c.Routes[i].WorkspaceID == workspaceID {
            return &c.Routes[i]
        }
    }
    return nil
}

// LoadRoutingConfig reads + parses the YAML file at path.
func LoadRoutingConfig(path string) (*RoutingConfig, error) {
    data, err := os.ReadFile(path)
    if err != nil {
        return nil, fmt.Errorf("read routing config: %w", err)
    }
    var cfg RoutingConfig
    if err := yaml.Unmarshal(data, &cfg); err != nil {
        return nil, fmt.Errorf("parse routing config: %w", err)
    }
    return &cfg, nil
}
