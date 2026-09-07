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
// F2 ships the routing structure + auth; F6 expands with full tool surface.
func RegisterMCPRoutes(app *fiber.App, hub *stream.Hub, idp auth.IdentityProvider, allowlist []string) {
	upgrader := websocket.Upgrader{
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	auth.RequireBearer(app, idp, allowlist)
	app.Get("/mcp", func(c fiber.Ctx) error {
		// F2: only auth + upgrade scaffold. Full JSON-RPC surface in F6.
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
