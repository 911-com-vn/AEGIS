package router

import (
	"encoding/json"
	"log"
	"net/http"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gorilla/websocket"
)

// RegisterTunnelRoute mounts the node tunnel WSS endpoint at
// /aegis/v1/tunnel (F1 Task 3 + F2 Task 7). Node daemons connect
// OUTBOUND over WSS and send:
//   { "kind": "identity", "node_id": "..." }   on open
//   { "kind": "heartbeat", "ts": ... }         every 10s
//
// The gateway registers the node in the Registry (Online:true) and
// refreshes LastHeartbeat on each message. On disconnect the node is
// marked offline; SweepOffline (F2-T3) later emits run.orphaned for any
// in-flight runs.
func RegisterTunnelRoute(app *fiber.App, reg *cluster.Registry) {
	upgrader := websocket.Upgrader{
		// Dev: allow any origin. Production must restrict to node origins
		// (or rely on mTLS client certs per F3).
		CheckOrigin: func(r *http.Request) bool { return true },
	}

	app.Get("/aegis/v1/tunnel", func(c fiber.Ctx) error {
		return adaptor.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := upgrader.Upgrade(w, r, nil)
			if err != nil {
				return
			}
			defer func() { _ = conn.Close() }()

			nodeID := ""
			for {
				_, data, err := conn.ReadMessage()
				if err != nil {
					break
				}
				var msg struct {
					Kind         string              `json:"kind"`
					NodeID       string              `json:"node_id"`
					Labels       []string            `json:"labels,omitempty"`
					Models       []cluster.NodeModel `json:"models,omitempty"`
					DefaultModel string              `json:"default_model,omitempty"`
				}
				if err := json.Unmarshal(data, &msg); err != nil {
					continue
				}
				switch msg.Kind {
				case "identity":
					nodeID = msg.NodeID
					reg.Register(nodeID, time.Now())
					// F17 §8.1 / W13: runner labels (incl. isolation:*) are
					// sanitized by the registry before PickNodeFor sees them.
					reg.SetLabels(nodeID, msg.Labels)
					if len(msg.Models) > 0 || msg.DefaultModel != "" {
						reg.SetModels(nodeID, msg.Models, msg.DefaultModel)
					}
					log.Printf("aegis-gateway: node %s registered via tunnel (%d labels, %d models)", nodeID, len(cluster.SanitizeLabels(msg.Labels)), len(cluster.SanitizeModels(msg.Models)))
				case "heartbeat":
					if nodeID != "" {
						reg.TouchHeartbeat(nodeID, time.Now())
					}
				}
			}
			// Connection closed: mark the node offline.
			if nodeID != "" {
				reg.SetOffline(nodeID, time.Now())
				log.Printf("aegis-gateway: node %s offline (tunnel closed)", nodeID)
			}
		}))(c)
	})
}
