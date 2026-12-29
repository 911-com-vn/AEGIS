package router

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/sandbox/snapshot"
	"github.com/gofiber/fiber/v3"
)

// SandboxOpsDeps bundles live runtime instances for DF-03 (JobTunnelManager),
// DF-04 (SuspendLatch), and DF-05 (tar+zstd snapshot.Manager).
type SandboxOpsDeps struct {
	Tunnels      *JobTunnelManager
	Latch        *cluster.SuspendLatch
	Snapshots    *snapshot.Manager
	SnapshotRoot string
	MaxSnapBytes int64
}

// RegisterSandboxOpsRoutes mounts admin-only sandbox tunnel, suspend latch, and
// streaming snapshot routes.
func RegisterSandboxOpsRoutes(api fiber.Router, d SandboxOpsDeps) {
	if api == nil {
		return
	}
	if d.Tunnels != nil {
		tg := api.Group("/job-tunnels", authz.RequireAdminFlag)
		tg.Post("/", func(c fiber.Ctx) error {
			id, tokPath, err := d.Tunnels.Create()
			if err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			// Never return raw token material; only public ID + token path (DF-03).
			return c.Status(http.StatusCreated).JSON(fiber.Map{"tunnel_id": id, "token_path": tokPath})
		})
		tg.Post("/:id/auth-check", func(c fiber.Ctx) error {
			hdr := http.Header{}
			if tok := strings.TrimSpace(c.Get(HeaderJobTunnelToken)); tok != "" {
				hdr.Set(HeaderJobTunnelToken, tok)
			}
			if err := d.Tunnels.AuthenticateAndStrip(c.Params("id"), hdr); err != nil {
				return c.Status(http.StatusNotFound).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"ok": true, "header_stripped": hdr.Get(HeaderJobTunnelToken) == ""})
		})
		tg.Delete("/:id", func(c fiber.Ctx) error {
			d.Tunnels.Close(c.Params("id"))
			return c.SendStatus(http.StatusNoContent)
		})
	}

	if d.Latch != nil {
		api.Post("/system/suspend/admit-check", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			done, err := d.Latch.Admit()
			if err != nil {
				return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": err.Error()})
			}
			done()
			return c.JSON(fiber.Map{"admitted": true})
		})
		api.Post("/system/suspend/reopen", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			d.Latch.Reopen()
			return c.JSON(fiber.Map{"reopened": true})
		})
	}

	if d.Snapshots != nil {
		root := d.SnapshotRoot
		if root == "" {
			root = filepath.Join("data", "sandbox-home")
		}
		maxBytes := d.MaxSnapBytes
		if maxBytes <= 0 {
			maxBytes = 64 << 20 // 64 MiB default safety cap
		}
		api.Post("/system/snapshot/save", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			var body struct {
				Excludes []string `json:"excludes"`
			}
			if len(bytes.TrimSpace(c.Body())) > 0 {
				if err := c.Bind().Body(&body); err != nil {
					return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
				}
			}
			if err := os.MkdirAll(root, 0o700); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			ctx, cancel := context.WithCancel(c.Context())
			defer cancel()
			if d.Latch != nil {
				if err := d.Latch.Begin(nil, cancel); err != nil {
					return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
				}
				defer d.Latch.EndSave()
			}
			var buf bytes.Buffer
			_, err := d.Snapshots.Save(ctx, root, body.Excludes, maxBytes, &buf)
			if errors.Is(err, snapshot.ErrSnapshotBusy) {
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			if err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			c.Set("Content-Type", "application/zstd")
			return c.Send(buf.Bytes())
		})
		api.Post("/system/snapshot/restore", authz.RequireAdminFlag, func(c fiber.Ctx) error {
			if err := os.MkdirAll(root, 0o700); err != nil {
				return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
			}
			err := d.Snapshots.Restore(c.Context(), root, bytes.NewReader(c.Body()), maxBytes)
			if errors.Is(err, snapshot.ErrSnapshotBusy) {
				return c.Status(http.StatusConflict).JSON(fiber.Map{"error": err.Error()})
			}
			if err != nil {
				return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
			}
			return c.JSON(fiber.Map{"restored": true})
		})
	}
}
