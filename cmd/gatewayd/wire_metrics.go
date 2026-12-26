// GET /metrics: Go runtime collectors plus the AEGIS metrics.
package main

import (
	"log"
	"net"
	"strings"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/metrics"
	"github.com/gofiber/fiber/v3"
	"github.com/gofiber/fiber/v3/middleware/adaptor"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// metricsTokenEnv is the bearer token a remote Prometheus presents.
const metricsTokenEnv = "AEGIS_METRICS_TOKEN"

// registerMetricsRoute serves /metrics. The series carry workspace IDs, so
// without a token only loopback clients may read them.
func registerMetricsRoute(app *fiber.App, token string) {
	if token == "" {
		log.Printf("gatewayd: %s unset; /metrics answers loopback clients only", metricsTokenEnv)
	}
	h := adaptor.HTTPHandler(promhttp.HandlerFor(
		prometheus.Gatherers{prometheus.DefaultGatherer, metrics.Default.Reg}, promhttp.HandlerOpts{}))
	app.Get("/metrics", func(c fiber.Ctx) error {
		if token == "" {
			if ip := net.ParseIP(c.IP()); ip == nil || !ip.IsLoopback() {
				return c.SendStatus(fiber.StatusForbidden)
			}
			return h(c)
		}
		presented, ok := strings.CutPrefix(c.Get("Authorization"), "Bearer ")
		if !ok || !auth.SameSecret(presented, token) {
			return c.SendStatus(fiber.StatusUnauthorized)
		}
		return h(c)
	})
}
