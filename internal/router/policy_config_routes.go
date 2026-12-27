package router

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/approval"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/gofiber/fiber/v3"
)

func policyConfigWriteEnabled() bool {
	return os.Getenv("AEGIS_CONFIG_WRITE_ENABLED") == "1"
}

func resolvePolicyPath(envKey, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(envKey)); v != "" {
		return v
	}
	return fallback
}

func atomicWriteFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// RegisterPolicyConfigRoutes mounts admin-only F7 (aegis_interceptors.yaml) and
// F5 (aegis_routing.yaml) inspection/validation endpoints. Writes require
// AEGIS_CONFIG_WRITE_ENABLED=1 (safe read-only default in immutable containers).
func RegisterPolicyConfigRoutes(api fiber.Router, ledger audit.Ledger) {
	if api == nil {
		return
	}
	g := api.Group("/system", authz.RequireAdminFlag)

	register := func(route, envKey, fallback, action string, validate func(tmpPath string) error) {
		g.Get(route, func(c fiber.Ctx) error {
			path := resolvePolicyPath(envKey, fallback)
			raw, err := os.ReadFile(path)
			exists := err == nil
			content := ""
			if exists {
				content = string(raw)
			}
			return c.JSON(fiber.Map{
				"path":           path,
				"exists":         exists,
				"content":        content,
				"write_enabled":  policyConfigWriteEnabled(),
			})
		})

		g.Put(route, func(c fiber.Ctx) error {
			if !policyConfigWriteEnabled() {
				return c.Status(fiber.StatusForbidden).JSON(fiber.Map{
					"error": "config_write_disabled",
					"hint":  "Set AEGIS_CONFIG_WRITE_ENABLED=1 to permit editing YAML policies from the console.",
				})
			}
			var body struct {
				Content string `json:"content"`
			}
			if err := c.Bind().Body(&body); err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
			}
			tmpDir, err := os.MkdirTemp("", "aegis-policy-*")
			if err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "tempdir_failed"})
			}
			defer func() { _ = os.RemoveAll(tmpDir) }()
			tmpFile := filepath.Join(tmpDir, filepath.Base(fallback))
			if err := os.WriteFile(tmpFile, []byte(body.Content), 0o600); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "write_failed"})
			}
			if err := validate(tmpFile); err != nil {
				return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "validation_failed", "detail": err.Error()})
			}
			path := resolvePolicyPath(envKey, fallback)
			if err := atomicWriteFile(path, []byte(body.Content)); err != nil {
				return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "save_failed", "detail": err.Error()})
			}
			if ledger != nil {
				actor := ""
				if p, ok := auth.PrincipalFrom(c); ok {
					actor = p.ID
				}
				_, _ = ledger.Append(c.Context(), audit.Event{
					OccurredAt:  time.Now().UTC(),
					WorkspaceID: "*",
					PrincipalID: actor,
					Action:      action,
					Command:     path,
					Outcome:     "ok",
				})
			}
			return c.JSON(fiber.Map{"ok": true, "path": path})
		})
	}

	register("/interceptors", "AEGIS_INTERCEPTOR_CONFIG", "aegis_interceptors.yaml", "system.interceptors.update", func(p string) error {
		_, err := LoadInterceptorPolicy(p)
		return err
	})
	register("/routing", "AEGIS_ROUTING_CONFIG", "aegis_routing.yaml", "system.routing.update", func(p string) error {
		_, err := approval.LoadRoutingConfig(p)
		return err
	})
}
