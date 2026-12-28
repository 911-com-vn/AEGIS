package router

import (
	"crypto/rand"
	"encoding/hex"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

type ChatConnectorBinding struct {
	ID                 string    `json:"id"`
	WorkspaceID        string    `json:"workspace_id"`
	Provider           string    `json:"provider"`
	ExternalChannelID  string    `json:"external_channel_id"`
	FactoryID          string    `json:"factory_id,omitempty"`
	Enabled            bool      `json:"enabled"`
	AllowGateDecisions bool      `json:"allow_gate_decisions"`
	CreatedBy          string    `json:"created_by"`
	CreatedAt          time.Time `json:"created_at"`
}

type NodeProbeReport struct {
	NodeID       string    `json:"node_id"`
	Engine       string    `json:"engine"`
	Status       string    `json:"status"`
	FailureClass string    `json:"failure_class,omitempty"`
	Retryable    bool      `json:"retryable"`
	Detail       string    `json:"detail,omitempty"`
	ProbedAt     time.Time `json:"probed_at"`
}

type ConnectorAndProbeStore struct {
	mu       sync.RWMutex
	bindings map[string]ChatConnectorBinding // id -> binding
	probes   map[string]NodeProbeReport      // node|engine -> report
}

func NewConnectorAndProbeStore() *ConnectorAndProbeStore {
	return &ConnectorAndProbeStore{
		bindings: map[string]ChatConnectorBinding{},
		probes:   map[string]NodeProbeReport{},
	}
}

func newConnID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "conn_" + hex.EncodeToString(b[:])
}

// RegisterChatConnectorAndProbeRoutes mounts Chat Connector bindings (#20) and
// Node Pre-Flight Probe reports (#19) on /api/v1/* (Paperclip Wave 10).
func RegisterChatConnectorAndProbeRoutes(api fiber.Router, store *ConnectorAndProbeStore) {
	if api == nil || store == nil {
		return
	}

	api.Get("/connectors/chat", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		p, ok := auth.PrincipalFrom(c)
		if !ok || p.ID == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		store.mu.RLock()
		out := make([]ChatConnectorBinding, 0, len(store.bindings))
		for _, b := range store.bindings {
			if p.HasWorkspaceAccess(b.WorkspaceID) {
				out = append(out, b)
			}
		}
		store.mu.RUnlock()
		return c.JSON(fiber.Map{"bindings": out})
	})

	api.Post("/connectors/chat", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		p, _ := auth.PrincipalFrom(c)
		var body ChatConnectorBinding
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid_json"})
		}
		if strings.TrimSpace(body.Provider) == "" || strings.TrimSpace(body.ExternalChannelID) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "provider_and_channel_required"})
		}
		if body.ID == "" {
			body.ID = newConnID()
		}
		if body.WorkspaceID == "" {
			body.WorkspaceID = "ws_default"
		}
		body.Enabled = true
		body.CreatedBy = p.ID
		body.CreatedAt = time.Now().UTC()
		store.mu.Lock()
		store.bindings[body.ID] = body
		store.mu.Unlock()
		return c.Status(http.StatusCreated).JSON(fiber.Map{"binding": body})
	})

	api.Get("/nodes/probes", authz.RequireScope(authz.ScopeFactoryRead), func(c fiber.Ctx) error {
		store.mu.RLock()
		out := make([]NodeProbeReport, 0, len(store.probes))
		for _, r := range store.probes {
			out = append(out, r)
		}
		store.mu.RUnlock()
		return c.JSON(fiber.Map{"probes": out})
	})

	api.Post("/nodes/:id/probes", authz.RequireAdminFlag, func(c fiber.Ctx) error {
		var body NodeProbeReport
		if err := c.Bind().Body(&body); err != nil || strings.TrimSpace(body.Engine) == "" {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "engine_required"})
		}
		body.NodeID = c.Params("id")
		if body.ProbedAt.IsZero() {
			body.ProbedAt = time.Now().UTC()
		}
		store.mu.Lock()
		store.probes[body.NodeID+"|"+body.Engine] = body
		store.mu.Unlock()
		return c.JSON(fiber.Map{"probe": body})
	})
}
