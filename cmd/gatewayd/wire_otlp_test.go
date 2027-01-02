package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/metrics"
	"github.com/aegis/aegis/internal/redact"
)

func TestOTLPAllowedLoopback(t *testing.T) {
	tests := []struct {
		name     string
		endpoint string
		want     []string
	}{
		{
			name:     "ipv4 loopback explicit port",
			endpoint: "http://127.0.0.1:6006/v1/traces",
			want:     []string{"127.0.0.1:6006"},
		},
		{
			name:     "localhost explicit port",
			endpoint: "http://localhost:6006/v1/traces",
			want:     []string{"localhost:6006"},
		},
		{
			name:     "ipv6 loopback explicit port",
			endpoint: "http://[::1]:6006/v1/traces",
			want:     []string{"[::1]:6006"},
		},
		{
			name:     "localhost default https port",
			endpoint: "https://localhost/v1/traces",
			want:     []string{"localhost:443"},
		},
		{
			name:     "metadata IP denied",
			endpoint: "http://169.254.169.254/latest/meta-data",
			want:     nil,
		},
		{
			name:     "private RFC1918 IP denied",
			endpoint: "http://10.0.0.5:6006/v1/traces",
			want:     nil,
		},
		{
			name:     "public host returns nil",
			endpoint: "https://otlp.example.com/v1/traces",
			want:     nil,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := otlpAllowedLoopback(tc.endpoint)
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("otlpAllowedLoopback(%q) = %v, want %v", tc.endpoint, got, tc.want)
			}
		})
	}
}

func TestOTLPLoopbackExportAcked(t *testing.T) {
	var received int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		received++
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	endpoint := srv.URL + "/v1/traces"
	cfg := metrics.OTLPConfig{
		Endpoint:    endpoint,
		ServiceName: "aegis-gateway-test",
		Timeout:     5 * time.Second,
	}
	client := redact.NewSSRFSafeHTTPClientWithAllowedLoopback(cfg.Timeout, otlpAllowedLoopback(cfg.Endpoint))
	exp := metrics.NewOTLPExporter(cfg, client)

	spans := metrics.BuildRunSpanTree(metrics.RunTraceInput{
		RunID:      "run_test_loopback",
		Status:     "done",
		EndedAt:    time.Now().UTC(),
		DurationMs: 1200,
	})
	st, err := exp.ExportSpans(context.Background(), spans)
	if err != nil {
		t.Fatalf("ExportSpans failed: %v", err)
	}
	if st != metrics.DeliveryAcked {
		t.Fatalf("status = %q, want %q", st, metrics.DeliveryAcked)
	}
	if received != 1 {
		t.Fatalf("collector received %d requests, want 1", received)
	}
}
