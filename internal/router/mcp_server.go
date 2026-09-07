package router

import (
	"log"
	"net/http"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gorilla/websocket"
)

// RegisterMCPRoutes attaches the MCP WebSocket surface.
//
// F3 ships the routing structure; the F3 stub is anonymous. Full
// authentication is added in F6 (per spec §F3.5: MCP surface is
// auth-required). DO NOT install auth.RequireBearer here on *fiber.App:
// it would fire on every route — including /healthz — and break S3
// (anonymous /healthz) per spec §20.2. Auth lives in RegisterRoutes,
// scoped to /api/v1.
func RegisterMCPRoutes(app *fiber.App, hub *stream.Hub, idp auth.IdentityProvider, allowlist []string) {
	_ = idp        // reserved for F6 (auth integration with MCP surface)
	_ = allowlist  // reserved for F6 (CORS policy for MCP)

	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	app.Get("/mcp", func(c fiber.Ctx) error {
		// F3: upgrade scaffold only. Full JSON-RPC surface + auth in F6.
		// Bridge fiber.Ctx to net/http via adaptor.HTTPHandler so we can
		// delegate to the gorilla/websocket upgrader (net/http).
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			for {
				_, data, err := conn.ReadMessage()
				if err != nil {
					return
				}
				log.Printf("mcp: received %d bytes", len(data))
				// Echo for now.
				_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"jsonrpc":"2.0","id":1,"result":"ok"}`))
			}
		}))(c)
	})
	_ = hub // reserved for F6 broadcast wiring
}
