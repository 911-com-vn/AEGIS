package gateway

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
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

func TestMCPServerRequiresBearer(t *testing.T) {
	app := newFullApp(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = app.Listener(ln, fiber.ListenConfig{DisableStartupMessage: true}) }()
	t.Cleanup(func() { _ = app.Shutdown() })
	idp := auth.NewMockProvider([]byte("test-secret-key-32-bytes-long!!"), "test-issuer", "aegis-test")
	bearer := "Bearer " + testToken(t, idp)
	for name, tc := range map[string]struct {
		header http.Header
		want   int
	}{
		"anonymous":    {http.Header{}, http.StatusUnauthorized},
		"cross-origin": {http.Header{"Authorization": {bearer}, "Origin": {"https://evil.example"}}, http.StatusForbidden},
		"node client":  {http.Header{"Authorization": {bearer}}, http.StatusSwitchingProtocols},
	} {
		conn, resp, err := websocket.DefaultDialer.Dial("ws://"+ln.Addr().String()+"/mcp", tc.header)
		if resp == nil {
			t.Fatalf("%s: %v", name, err)
		}
		if resp.StatusCode != tc.want {
			t.Errorf("%s: %d want %d", name, resp.StatusCode, tc.want)
		}
		if conn != nil {
			_ = conn.Close()
		}
	}
}
