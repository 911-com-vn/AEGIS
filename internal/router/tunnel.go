package router

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/gorilla/websocket"
)

var (
	tunnelConnsMu sync.Mutex
	tunnelConns   = map[*websocket.Conn]string{}
)

// ActiveTunnelCount returns the number of live WS node tunnel connections.
func ActiveTunnelCount() int {
	tunnelConnsMu.Lock()
	defer tunnelConnsMu.Unlock()
	return len(tunnelConns)
}

// DrainActiveTunnelsWave closes active WS tunnels in wave batches using WS
// close code 1012 (WSCloseServiceRestart) per F17-Δ6 #33/#34.
func DrainActiveTunnelsWave(perSecond int) (waveSize, waves int) {
	tunnelConnsMu.Lock()
	conns := make([]*websocket.Conn, 0, len(tunnelConns))
	for c := range tunnelConns {
		conns = append(conns, c)
	}
	tunnelConnsMu.Unlock()

	waveSize, waves = ComputeDrainWaves(len(conns), perSecond)
	if len(conns) == 0 {
		return 0, 0
	}
	for i := 0; i < len(conns); i += waveSize {
		end := i + waveSize
		if end > len(conns) {
			end = len(conns)
		}
		for _, c := range conns[i:end] {
			_ = c.WriteControl(
				websocket.CloseMessage,
				websocket.FormatCloseMessage(WSCloseServiceRestart, "gateway draining"),
				time.Now().Add(2*time.Second),
			)
			_ = c.Close()
		}
		if end < len(conns) {
			time.Sleep(50 * time.Millisecond)
		}
	}
	return waveSize, waves
}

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
			tunnelConnsMu.Lock()
			tunnelConns[conn] = ""
			tunnelConnsMu.Unlock()
			defer func() {
				tunnelConnsMu.Lock()
				delete(tunnelConns, conn)
				tunnelConnsMu.Unlock()
				_ = conn.Close()
			}()

			nodeID := ""
			for {
				_, data, err := conn.ReadMessage()
				if err != nil {
					break
				}
				var msg struct {
					Kind           string              `json:"kind"`
					NodeID         string              `json:"node_id"`
					Labels         []string            `json:"labels,omitempty"`
					Models         []cluster.NodeModel `json:"models,omitempty"`
					DefaultModel   string              `json:"default_model,omitempty"`
					MachineMetrics *NodeMetricRecord   `json:"machine_metrics,omitempty"`
				}
				if err := json.Unmarshal(data, &msg); err != nil {
					continue
				}
				switch msg.Kind {
				case "identity":
					nodeID = msg.NodeID
					tunnelConnsMu.Lock()
					tunnelConns[conn] = nodeID
					tunnelConnsMu.Unlock()
					reg.Register(nodeID, time.Now())
					// F17 §8.1 / W13: runner labels (incl. isolation:*) are
					// sanitized by the registry before PickNodeFor sees them.
					reg.SetLabels(nodeID, msg.Labels)
					if len(msg.Models) > 0 || msg.DefaultModel != "" {
						reg.SetModels(nodeID, msg.Models, msg.DefaultModel)
					}
					if TunnelOpsHooks != nil && TunnelOpsHooks.OnIdentity != nil {
						hctx, hcancel := context.WithTimeout(context.Background(), 5*time.Second)
						TunnelOpsHooks.OnIdentity(hctx, nodeID)
						hcancel()
					}
					if msg.MachineMetrics != nil && TunnelOpsHooks != nil && TunnelOpsHooks.OnMetrics != nil {
						rec := *msg.MachineMetrics
						rec.NodeID = nodeID
						mctx, mcancel := context.WithTimeout(context.Background(), 5*time.Second)
						TunnelOpsHooks.OnMetrics(mctx, rec)
						mcancel()
					}
					log.Printf("aegis-gateway: node %s registered via tunnel (%d labels, %d models)", nodeID, len(cluster.SanitizeLabels(msg.Labels)), len(cluster.SanitizeModels(msg.Models)))
				case "heartbeat":
					if nodeID != "" {
						reg.TouchHeartbeat(nodeID, time.Now())
						if msg.MachineMetrics != nil && TunnelOpsHooks != nil && TunnelOpsHooks.OnMetrics != nil {
							rec := *msg.MachineMetrics
							rec.NodeID = nodeID
							mctx, mcancel := context.WithTimeout(context.Background(), 5*time.Second)
							TunnelOpsHooks.OnMetrics(mctx, rec)
							mcancel()
						}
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
