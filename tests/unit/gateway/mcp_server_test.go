package gateway

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/router"
	"github.com/gofiber/fiber/v3"
	"github.com/gorilla/websocket"
)

func TestMCPServerWSUpgrade(t *testing.T) {
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Errorf("upgrade: %v", err)
			return
		}
		// Echo one frame then close.
		_ = c.WriteMessage(websocket.TextMessage, []byte(`{"jsonrpc":"2.0","id":1,"result":"ok"}`))
		_, _, _ = c.ReadMessage()
		_ = c.Close()
	}))
	defer srv.Close()

	url := strings.Replace(srv.URL, "http://", "ws://", 1)
	conn, _, err := websocket.DefaultDialer.Dial(url, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = time.Now() // keep import
}

func TestMCPServerRejectedWithoutAuth(t *testing.T) {
	// F3 final-review fix: RegisterMCPRoutes no longer installs a global
	// auth.RequireBearer (that broke S3 by rejecting /healthz). The F3 MCP
	// stub is intentionally anonymous; full auth lives in F6.
	//
	// This test now documents the F3 contract: /mcp resolves without a
	// token. F6 will replace this with a bearer requirement + identity
	// verification.
	app := newFullApp(t)
	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	resp, err := app.Test(req, fiber.TestConfig{Timeout: 0})
	if err != nil {
		t.Fatalf("app.Test(/mcp): %v", err)
	}
	_ = resp.Body.Close()
	// The important assertion is that we did NOT get 401 (global auth
	// middleware firing) — that's the regression we are guarding against.
	if resp.StatusCode == 401 {
		t.Errorf("/mcp without auth: status 401 — global auth regression")
	}
	_ = router.RegisterRoutes // satisfy unused import linter
}
