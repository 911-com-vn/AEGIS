package router

import (
	"net/http"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// A2AAgentCard describes a published AEGIS Factory in A2A 1.0 format (AG-25).
type A2AAgentCard struct {
	Name                string                `json:"name"`
	Description         string                `json:"description"`
	Version             string                `json:"version"`
	SupportedInterfaces []A2AInterface        `json:"supportedInterfaces"`
	Capabilities        A2ACapabilities       `json:"capabilities"`
	DefaultInputModes   []string              `json:"defaultInputModes"`
	DefaultOutputModes  []string              `json:"defaultOutputModes"`
	Skills              []A2ASkill            `json:"skills"`
	SecuritySchemes     map[string]any        `json:"securitySchemes"`
	Security            []map[string][]string `json:"security"`
}

type A2AInterface struct {
	URL             string `json:"url"`
	ProtocolBinding string `json:"protocolBinding"`
	ProtocolVersion string `json:"protocolVersion"`
}

type A2ACapabilities struct {
	Streaming         bool `json:"streaming"`
	PushNotifications bool `json:"pushNotifications"`
}

type A2ASkill struct {
	ID          string   `json:"id"`
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tags        []string `json:"tags"`
}

// BuildFactoryAgentCard constructs the A2A 1.0 AgentCard for one factory.
func BuildFactoryAgentCard(factoryID, name, description, version, endpointURL string) A2AAgentCard {
	if strings.TrimSpace(name) == "" {
		name = factoryID
	}
	if strings.TrimSpace(description) == "" {
		description = name
	}
	if strings.TrimSpace(version) == "" {
		version = "1.0.0"
	}
	return A2AAgentCard{
		Name:        name,
		Description: description,
		Version:     version,
		SupportedInterfaces: []A2AInterface{
			{URL: endpointURL, ProtocolBinding: "JSONRPC", ProtocolVersion: "1.0"},
			{URL: endpointURL, ProtocolBinding: "JSONRPC", ProtocolVersion: "0.3"},
		},
		Capabilities: A2ACapabilities{
			Streaming:         true,
			PushNotifications: false,
		},
		DefaultInputModes:  []string{"text/plain", "application/json"},
		DefaultOutputModes: []string{"application/json", "text/plain"},
		Skills: []A2ASkill{
			{
				ID:          factoryID,
				Name:        name,
				Description: description,
				Tags:        []string{"aegis", "software-factory"},
			},
		},
		SecuritySchemes: map[string]any{
			"bearerAuth": map[string]any{
				"type":         "http",
				"scheme":       "bearer",
				"bearerFormat": "JWT",
			},
		},
		Security: []map[string][]string{
			{"bearerAuth": {}},
		},
	}
}

// RegisterFactoryA2ACardRoute mounts GET /api/v1/factories/:id/.well-known/agent-card.json
// behind workspace authorization (404 cross-workspace).
func RegisterFactoryA2ACardRoute(api fiber.Router, factories FactoryStore) {
	if api == nil || factories == nil {
		return
	}
	api.Get("/factories/:id/.well-known/agent-card.json", func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		f, err := factories.GetFactory(c.Context(), strings.Clone(c.Params("id")))
		if err != nil || !principalCanAccess(p, f.WorkspaceID) {
			return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": "factory_not_found"})
		}
		c.Locals("audit.workspace_id", f.WorkspaceID)
		rawHost := strings.TrimSpace(string(c.Request().Header.Peek("Host")))
		if rawHost == "" {
			rawHost = strings.TrimSpace(c.Hostname())
		}
		if rawHost == "" || strings.ContainsAny(rawHost, " \t\r\n,/") || !validHostHeaderRe.MatchString(rawHost) {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_host"})
		}
		scheme := "https"
		if strings.EqualFold(c.Protocol(), "http") {
			scheme = "http"
		}
		endpoint := scheme + "://" + rawHost + "/api/v1/factories/" + f.ID + "/work-items"
		card := BuildFactoryAgentCard(f.ID, f.Name, f.Description, "1.0.0", endpoint)
		return c.JSON(card)
	})
}
