package router

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/metrics"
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

// NodeTokenEnv names the shared secret node daemons present on the tunnel.
const NodeTokenEnv = "AEGIS_NODE_TOKEN"

// tunnelCallerAllowed authenticates a node BEFORE the WebSocket upgrade. An
// online node receives dispatched runs, so an anonymous one could swallow them.
//
// Fail-closed: without a configured token every node is refused, except under
// AEGIS_DEV_AUTH=1 where the dev sign-in rule applies (loopback clients only,
// unless AEGIS_DEV_AUTH_ALLOW_REMOTE=1).
func tunnelCallerAllowed(c fiber.Ctx, nodeToken string) bool {
	if nodeToken == "" {
		return os.Getenv("AEGIS_DEV_AUTH") == "1" && devAuthCallerAllowed(c)
	}
	presented, ok := strings.CutPrefix(c.Get("Authorization"), "Bearer ")
	return ok && auth.SameSecret(presented, nodeToken)
}

// verifiedClientCert returns the client certificate the TLS layer checked
// against the node CA, or nil.
func verifiedClientCert(c fiber.Ctx) *x509.Certificate {
	st := c.RequestCtx().TLSConnectionState()
	if st == nil || len(st.VerifiedChains) == 0 || len(st.VerifiedChains[0]) == 0 {
		return nil
	}
	return st.VerifiedChains[0][0]
}

// certNamesNode reports whether cert was issued for nodeID, by common name or
// DNS name.
func certNamesNode(cert *x509.Certificate, nodeID string) bool {
	return cert.Subject.CommonName == nodeID || slices.Contains(cert.DNSNames, nodeID)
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
//
// nodeToken is the shared secret nodes send as "Authorization: Bearer"; see
// tunnelCallerAllowed for what an empty value means. The token is the same for
// every node; requireCert adds a verified client certificate, which also fixes
// the node ID the connection may register. revoked, which may be nil, is asked
// on every message, so revoking a certificate also ends an open tunnel.
func RegisterTunnelRoute(app *fiber.App, reg *cluster.Registry, nodeToken string, requireCert bool, revoked func(*x509.Certificate) bool) {
	// The default CheckOrigin refuses cross-origin browser pages and accepts
	// node daemons, which send no Origin header.
	upgrader := websocket.Upgrader{}

	app.Get("/aegis/v1/tunnel", func(c fiber.Ctx) error {
		if DefaultDrainController.State().Draining {
			return c.Status(fiber.StatusServiceUnavailable).JSON(fiber.Map{"error": "gateway draining"})
		}
		if !tunnelCallerAllowed(c, nodeToken) {
			return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "node authentication required"})
		}
		var cert *x509.Certificate
		if requireCert {
			if cert = verifiedClientCert(c); cert == nil {
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "node client certificate required"})
			}
			if revoked != nil && revoked(cert) {
				log.Printf("aegis-gateway: tunnel refused: certificate %q (serial %x) is revoked", cert.Subject.CommonName, cert.SerialNumber)
				return c.Status(fiber.StatusUnauthorized).JSON(fiber.Map{"error": "node client certificate revoked"})
			}
		}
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
				if cert != nil && revoked != nil && revoked(cert) {
					log.Printf("aegis-gateway: tunnel closed: certificate %q (serial %x) is revoked", cert.Subject.CommonName, cert.SerialNumber)
					break
				}
				var msg struct {
					Kind           string              `json:"kind"`
					NodeID         string              `json:"node_id"`
					Labels         []string            `json:"labels,omitempty"`
					Models         []cluster.NodeModel `json:"models,omitempty"`
					DefaultModel   string              `json:"default_model,omitempty"`
					Confirms       bool                `json:"confirms_dispatch,omitempty"`
					MaxConcurrency int                 `json:"max_concurrency,omitempty"`
					Weight         int                 `json:"weight,omitempty"`
					MachineMetrics *NodeMetricRecord   `json:"machine_metrics,omitempty"`
				}
				if err := json.Unmarshal(data, &msg); err != nil {
					continue
				}
				switch msg.Kind {
				case "identity":
					// Nodes re-send identity to refresh models; the ID itself is
					// fixed for the life of the connection.
					if msg.NodeID == "" || (nodeID != "" && msg.NodeID != nodeID) {
						continue
					}
					if cert != nil && !certNamesNode(cert, msg.NodeID) {
						log.Printf("aegis-gateway: tunnel refused: certificate %q is not for node %q", cert.Subject.CommonName, msg.NodeID)
						return
					}
					nodeID = msg.NodeID
					tunnelConnsMu.Lock()
					tunnelConns[conn] = nodeID
					tunnelConnsMu.Unlock()
					// F17 §8.1 / W13: runner labels (incl. isolation:*) are
					// sanitized by the registry before PickNodeFor sees them.
					reg.RegisterNode(nodeID, time.Now(), msg.Labels, msg.Confirms)
					if msg.MaxConcurrency > 0 || msg.Weight > 0 {
						reg.SetCapacity(nodeID, msg.MaxConcurrency, msg.Weight)
					}
					if len(msg.Models) > 0 || msg.DefaultModel != "" {
						reg.SetModels(nodeID, msg.Models, msg.DefaultModel)
					}
					if TunnelOpsHooks != nil && TunnelOpsHooks.OnIdentity != nil {
						hctx, hcancel := context.WithTimeout(context.Background(), 5*time.Second)
						TunnelOpsHooks.OnIdentity(hctx, nodeID)
						hcancel()
					}
					if msg.MachineMetrics != nil {
						reg.UpdateMetrics(nodeID, msg.MachineMetrics.CPUPct, msg.MachineMetrics.RAMUsedPct, msg.MachineMetrics.DiskFreeBytes)
						if msg.MachineMetrics.ActiveRuns != nil {
							reg.SetActiveLoad(nodeID, *msg.MachineMetrics.ActiveRuns)
						}
						if delta := reg.UpdateReapedContainers(nodeID, msg.MachineMetrics.ReapedContainersTotal); delta > 0 {
							metrics.Default.OrphanContainersReaped.WithLabelValues(nodeID).Add(float64(delta))
						}
						if TunnelOpsHooks != nil && TunnelOpsHooks.OnMetrics != nil {
							rec := *msg.MachineMetrics
							rec.NodeID = nodeID
							mctx, mcancel := context.WithTimeout(context.Background(), 5*time.Second)
							TunnelOpsHooks.OnMetrics(mctx, rec)
							mcancel()
						}
					}
					log.Printf("aegis-gateway: node %s registered via tunnel (%d labels, %d models, cap=%d, weight=%d)", nodeID, len(cluster.SanitizeLabels(msg.Labels)), len(cluster.SanitizeModels(msg.Models)), msg.MaxConcurrency, msg.Weight)
				case "heartbeat":
					if nodeID != "" {
						reg.TouchHeartbeat(nodeID, time.Now())
						if msg.MachineMetrics != nil {
							reg.UpdateMetrics(nodeID, msg.MachineMetrics.CPUPct, msg.MachineMetrics.RAMUsedPct, msg.MachineMetrics.DiskFreeBytes)
							if msg.MachineMetrics.ActiveRuns != nil {
								reg.SetActiveLoad(nodeID, *msg.MachineMetrics.ActiveRuns)
							}
							if delta := reg.UpdateReapedContainers(nodeID, msg.MachineMetrics.ReapedContainersTotal); delta > 0 {
								metrics.Default.OrphanContainersReaped.WithLabelValues(nodeID).Add(float64(delta))
							}
							if TunnelOpsHooks != nil && TunnelOpsHooks.OnMetrics != nil {
								rec := *msg.MachineMetrics
								rec.NodeID = nodeID
								mctx, mcancel := context.WithTimeout(context.Background(), 5*time.Second)
								TunnelOpsHooks.OnMetrics(mctx, rec)
								mcancel()
							}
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
