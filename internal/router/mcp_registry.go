package router

import (
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/redact"
	"github.com/gofiber/fiber/v3"
)

// MaskedMCPSecret replaces sensitive MCP env/header values for callers without
// management permission (F17-Δ5 #2, mirroring OpenBot MASKED_MCP_SECRET).
const MaskedMCPSecret = "••••••••"

// MCPServerSpec is the single source of truth entry for an MCP server
// injected dynamically into worker engines instead of reading scattered
// .mcp.json / config.toml / opencode.json files.
type MCPServerSpec struct {
	Name      string            `json:"name"`
	Transport string            `json:"transport"` // stdio | http | sse
	Command   string            `json:"command,omitempty"`
	Args      []string          `json:"args,omitempty"`
	URL       string            `json:"url,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	ToolAllowlist  []string          `json:"tool_allowlist,omitempty"`
	ToolDenylist   []string          `json:"tool_denylist,omitempty"`
	Enabled        bool              `json:"enabled"`
}

// HasToolRestriction reports whether forwarding this MCP server unfiltered
// would risk re-enabling user-restricted tools (F17-Δ6 #41, Orca
// `antigravity-own-mcp-servers.ts`).
func (s MCPServerSpec) HasToolRestriction() bool {
	return len(s.ToolAllowlist) > 0 || len(s.ToolDenylist) > 0
}

// EngineMCPConfig is the normalized per-engine MCP injection payload.
type EngineMCPConfig struct {
	Engine     string                   `json:"engine"`
	MCPServers map[string]MCPServerSpec `json:"mcpServers"`
}

// MCPServerRegistry stores workspace MCP server definitions as SSOT.
type MCPServerRegistry struct {
	mu       sync.RWMutex
	servers  map[string]MCPServerSpec
	onUpsert func(MCPServerSpec) error
	onDelete func(string) error
}

// NewMCPServerRegistry creates an empty registry.
func NewMCPServerRegistry() *MCPServerRegistry {
	return &MCPServerRegistry{servers: map[string]MCPServerSpec{}}
}

// SetPersistence attaches optional persistence callbacks (e.g. Postgres 0024).
func (r *MCPServerRegistry) SetPersistence(onUpsert func(MCPServerSpec) error, onDelete func(string) error) {
	r.mu.Lock()
	r.onUpsert = onUpsert
	r.onDelete = onDelete
	r.mu.Unlock()
}

// Upsert validates and stores an MCP server specification.
func (r *MCPServerRegistry) Upsert(spec MCPServerSpec) error {
	name := strings.TrimSpace(spec.Name)
	if name == "" {
		return fmt.Errorf("mcp server name required")
	}
	transport := strings.ToLower(strings.TrimSpace(spec.Transport))
	if transport == "" {
		if spec.URL != "" {
			transport = "http"
		} else {
			transport = "stdio"
		}
	}
	switch transport {
	case "stdio":
		if strings.TrimSpace(spec.Command) == "" {
			return fmt.Errorf("stdio mcp server %q requires command", name)
		}
	case "http", "sse":
		if strings.TrimSpace(spec.URL) == "" {
			return fmt.Errorf("%s mcp server %q requires url", transport, name)
		}
	default:
		return fmt.Errorf("unsupported mcp transport %q", transport)
	}
	spec.Name = name
	spec.Transport = transport
	spec.Env = cloneStringMap(spec.Env)
	spec.Headers = cloneStringMap(spec.Headers)

	r.mu.Lock()
	if existing, ok := r.servers[name]; ok {
		oldDest := map[string]string{
			"transport": existing.Transport,
			"url":       existing.URL,
			"command":   existing.Command,
			"args":      strings.Join(existing.Args, "\x00"),
		}
		newDest := map[string]string{
			"transport": spec.Transport,
			"url":       spec.URL,
			"command":   spec.Command,
			"args":      strings.Join(spec.Args, "\x00"),
		}
		destChanged := redact.RequireCredentialOnDestinationChange(oldDest, newDest, false) != nil
		hasExistingCreds := len(existing.Env) > 0 || len(existing.Headers) > 0

		// DF-14 / R37: on destination change, NEVER carry over masked/stored
		// secrets — even if the caller also injects an unrelated fresh key.
		if destChanged && hasExistingCreds {
			if hasMaskedValue(spec.Env) || hasMaskedValue(spec.Headers) {
				r.mu.Unlock()
				return redact.ErrDestinationChangeRequiresCredential
			}
			if !hasReplacementForExistingCreds(existing.Env, spec.Env) &&
				!hasReplacementForExistingCreds(existing.Headers, spec.Headers) {
				r.mu.Unlock()
				return redact.ErrDestinationChangeRequiresCredential
			}
		}
		if !destChanged {
			// Preserve existing stored secrets ONLY when destination is unchanged.
			for k, v := range spec.Env {
				if v == MaskedMCPSecret {
					if prev, ok := existing.Env[k]; ok {
						spec.Env[k] = prev
					}
				}
			}
			for k, v := range spec.Headers {
				if v == MaskedMCPSecret {
					if prev, ok := existing.Headers[k]; ok {
						spec.Headers[k] = prev
					}
				}
			}
		}
	}
	r.servers[name] = spec
	cb := r.onUpsert
	r.mu.Unlock()
	if cb != nil {
		return cb(spec)
	}
	return nil
}

// Delete removes a server by name.
func (r *MCPServerRegistry) Delete(name string) bool {
	r.mu.Lock()
	if _, ok := r.servers[name]; !ok {
		r.mu.Unlock()
		return false
	}
	delete(r.servers, name)
	cb := r.onDelete
	r.mu.Unlock()
	if cb != nil {
		_ = cb(name)
	}
	return true
}

// List returns servers sorted by name. When canManage is false, env and header
// values are masked with MaskedMCPSecret.
func (r *MCPServerRegistry) List(canManage bool) []MCPServerSpec {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]MCPServerSpec, 0, len(r.servers))
	for _, s := range r.servers {
		out = append(out, copyMCPServer(s, canManage))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out
}

// RenderEngineConfig returns only enabled servers formatted for dynamic
// injection into the target engine ("claude", "codex", "opencode", "agy").
func (r *MCPServerRegistry) RenderEngineConfig(engine string) EngineMCPConfig {
	return r.RenderEngineConfigForAgent(engine, "", nil)
}

// RenderEngineConfigForAgent returns enabled, unrestricted MCP servers filtered
// by per-agent explicit access grants. Unconfigured agents retain access by
// default; an explicit allowed=false entry blocks injection.
func (r *MCPServerRegistry) RenderEngineConfigForAgent(engine, agentID string, access *MCPAccessStore) EngineMCPConfig {
	return r.RenderEngineConfigWithCheck(engine, agentID, func(aID, serverName string) bool {
		if access == nil || aID == "" {
			return true
		}
		if allowed, configured := access.CheckExplicit(aID, serverName); configured {
			return allowed
		}
		return true
	})
}

// RenderEngineConfigWithCheck filters enabled, unrestricted MCP servers using a
// custom allow predicate (e.g. Postgres-backed mcp_agent_grants lookup).
func (r *MCPServerRegistry) RenderEngineConfigWithCheck(engine, agentID string, allowFn func(agentID, serverName string) bool) EngineMCPConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg := EngineMCPConfig{
		Engine:     strings.ToLower(strings.TrimSpace(engine)),
		MCPServers: make(map[string]MCPServerSpec),
	}
	for name, s := range r.servers {
		if !s.Enabled || s.HasToolRestriction() {
			continue
		}
		if allowFn != nil && agentID != "" && !allowFn(agentID, name) {
			continue
		}
		cfg.MCPServers[name] = copyMCPServer(s, true)
	}
	return cfg
}

// RegisterMCPRegistryRoutes exposes SSOT MCP CRUD under /api/v1/mcp/servers.
func RegisterMCPRegistryRoutes(app *fiber.App, idp auth.IdentityProvider, reg *MCPServerRegistry) {
	if reg == nil {
		return
	}
	RegisterMCPRegistryRoutesOnAPI(app.Group("/api/v1", auth.RequireBearerHandler(idp)), reg)
}

// RegisterMCPRegistryRoutesOnAPI mounts /mcp/servers on an audit-wrapped /api/v1 router.
func RegisterMCPRegistryRoutesOnAPI(api fiber.Router, reg *MCPServerRegistry) {
	if api == nil || reg == nil {
		return
	}
	g := api.Group("/mcp/servers")

	g.Get("/", func(c fiber.Ctx) error {
		canManage := callerCanManageMCP(c)
		return c.JSON(fiber.Map{"servers": reg.List(canManage)})
	})

	g.Put("/:name", func(c fiber.Ctx) error {
		if !callerCanManageMCP(c) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "mcp_manage_required"})
		}
		var spec MCPServerSpec
		if err := c.Bind().Body(&spec); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		spec.Name = c.Params("name")
		if err := reg.Upsert(spec); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(fiber.Map{"server": copyMCPServer(spec, false)})
	})

	g.Delete("/:name", func(c fiber.Ctx) error {
		if !callerCanManageMCP(c) {
			return c.Status(fiber.StatusForbidden).JSON(fiber.Map{"error": "mcp_manage_required"})
		}
		if !reg.Delete(c.Params("name")) {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "not found"})
		}
		return c.JSON(fiber.Map{"deleted": true})
	})
}

// callerCanManageMCP reports whether the caller may edit MCP servers and read
// their unmasked secrets. Registered servers are injected into every agent run,
// so this is an admin permission; no verified principal means no.
func callerCanManageMCP(c fiber.Ctx) bool {
	p, ok := auth.PrincipalFrom(c)
	return ok && authz.HasAdminFlag(p)
}

func copyMCPServer(s MCPServerSpec, revealSecrets bool) MCPServerSpec {
	out := s
	out.Args = append([]string(nil), s.Args...)
	if revealSecrets {
		out.Env = cloneStringMap(s.Env)
		out.Headers = cloneStringMap(s.Headers)
	} else {
		out.Env = maskStringMap(s.Env)
		out.Headers = maskStringMap(s.Headers)
	}
	return out
}

func cloneStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}

func maskStringMap(src map[string]string) map[string]string {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]string, len(src))
	for k := range src {
		dst[k] = MaskedMCPSecret
	}
	return dst
}

func hasMaskedValue(m map[string]string) bool {
	for _, v := range m {
		if strings.TrimSpace(v) == MaskedMCPSecret {
			return true
		}
	}
	return false
}

func hasReplacementForExistingCreds(existing, incoming map[string]string) bool {
	for k := range existing {
		v := strings.TrimSpace(incoming[k])
		if v != "" && v != MaskedMCPSecret {
			return true
		}
	}
	return false
}
