package router

import "fmt"

// F21+ #55: Declarative UI & isolated-frame plugin manifest validator.

type PluginManifest struct {
	ID       string `json:"id"`
	Version  string `json:"version"`
	Sandbox  string `json:"sandbox"` // isolated-iframe required for UI panels
	HasPanel bool   `json:"has_panel"`
}

func ValidatePluginManifest(m PluginManifest) error {
	if m.ID == "" || m.Version == "" {
		return fmt.Errorf("plugin manifest requires id and version")
	}
	if m.HasPanel && m.Sandbox != "isolated-iframe" {
		return fmt.Errorf("plugin UI panel %q must declare sandbox=isolated-iframe", m.ID)
	}
	return nil
}
