package gateway

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/gorilla/websocket"
)

// startMockWSSNode starts an httptest server that upgrades to WSS and
// mimics the F1 node-daemon tunnel protocol (per arch §11.1).
func startMockWSSNode(t *testing.T, reg *cluster.Registry) (url string, stop func()) {
	t.Helper()
	upgrader := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			t.Logf("mock_wss upgrade: %v", err)
			return
		}
		// Read identity message: {"kind":"identity","node_id":"..."}
		_, msg, err := c.ReadMessage()
		if err != nil {
			t.Logf("mock_wss identity read: %v", err)
			_ = c.Close()
			return
		}
		var id struct {
			Kind   string `json:"kind"`
			NodeID string `json:"node_id"`
		}
		_ = json.Unmarshal(msg, &id)
		if id.NodeID != "" {
			reg.Upsert(cluster.NodeStatus{
				NodeID: id.NodeID, Online: true, Active: true, ActiveLoad: 0,
				LastHeartbeat: time.Now(),
			})
		}
		// Send heartbeats periodically; read heartbeats to update registry.
		go func() {
			t := time.NewTicker(2 * time.Second)
			defer t.Stop()
			for {
				select {
				case <-t.C:
					_ = c.WriteMessage(websocket.TextMessage, []byte(`{"kind":"heartbeat","ts":0}`))
					if id.NodeID != "" {
						reg.Upsert(cluster.NodeStatus{
							NodeID: id.NodeID, Online: true, Active: true, ActiveLoad: 0,
							LastHeartbeat: time.Now(),
						})
					}
				}
			}
		}()
	}))
	return srv.URL, srv.Close
}

func TestMockWSSRegistersNode(t *testing.T) {
	reg := cluster.NewRegistry()
	url, stop := startMockWSSNode(t, reg)
	defer stop()

	// Need to convert http URL to ws URL
	wsURL := strings.Replace(url, "http://", "ws://", 1) + "/tunnel"

	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	if err := conn.WriteMessage(websocket.TextMessage,
		[]byte(`{"kind":"identity","node_id":"node_mock"}`)); err != nil {
		t.Fatalf("write identity: %v", err)
	}

	// Give the server a moment to register, then check.
	time.Sleep(100 * time.Millisecond)
	_, ok := reg.Get("node_mock")
	if !ok {
		t.Error("mock node: expected registered, not found")
	}

	// Heartbeat test: after a few seconds the LastHeartbeat should update.
	_ = context.Background() // keep import
}

func TestMockWSSDispatchPicksRegisteredNode(t *testing.T) {
	reg := cluster.NewRegistry()
	url, stop := startMockWSSNode(t, reg)
	defer stop()
	wsURL := strings.Replace(url, "http://", "ws://", 1) + "/tunnel"
	conn, _, err := websocket.DefaultDialer.Dial(wsURL, nil)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = conn.WriteMessage(websocket.TextMessage, []byte(`{"kind":"identity","node_id":"node_d"}`))
	time.Sleep(100 * time.Millisecond)

	disp := cluster.NewDispatcher(reg)
	got, err := disp.PickNode(context.Background())
	if err != nil {
		t.Fatalf("PickNode: %v", err)
	}
	if got != "node_d" {
		t.Errorf("PickNode: got %q want node_d", got)
	}
}
