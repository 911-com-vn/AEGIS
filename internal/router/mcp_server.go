package router

import (
	"log"
	"net/http"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/stream"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gorilla/websocket"
)

// RegisterMCPRoutes attaches the MCP WebSocket surface. MCP clients use
// POST /mcp (mcp_rpc.go).
//
// It is a scaffold that answers every message with a fixed reply. The bearer
// check sits on this route only: installed on the app it would also guard
// /healthz, which must stay anonymous (S3).
func RegisterMCPRoutes(app *fiber.App, hub *stream.Hub, idp auth.IdentityProvider, allowlist []string) {
	_ = allowlist // reserved for F6 (CORS policy for MCP)

	// The default CheckOrigin refuses cross-origin browser pages.
	upgrader := websocket.Upgrader{}

	app.Get("/mcp", auth.RequireBearerHandler(idp), func(c fiber.Ctx) error {
		// An MCP client asking for a server event stream; 405 says there is none.
		if !strings.EqualFold(c.Get("Upgrade"), "websocket") {
			c.Set("Allow", "POST")
			return c.SendStatus(fiber.StatusMethodNotAllowed)
		}
		// Bridge fiber.Ctx to net/http via adaptor.HTTPHandler so we can
		// delegate to the gorilla/websocket upgrader (net/http).
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()
			conn.SetReadLimit(1 << 20)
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
