package routeadapter

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/workspace/preview"
	"github.com/aegis/aegis/internal/workspace/webhooks"
)

type stubPreviewStore struct {
	preview.Store
	upstream preview.Upstream
}

func (s *stubPreviewStore) GetUpstream(_ context.Context, _, _ string) (preview.Upstream, error) {
	return s.upstream, nil
}

func TestProxyHTTPClientReusesSinglePooledTransportAndCapsBody(t *testing.T) {
	b := &Backend{Guard: &webhooks.Guard{}, Now: time.Now}
	clients := make([]*http.Client, 16)
	var wg sync.WaitGroup
	wg.Add(len(clients))
	for i := range clients {
		go func(idx int) { defer wg.Done(); clients[idx] = b.proxyHTTPClient() }(i)
	}
	wg.Wait()
	tr, ok := clients[0].Transport.(*http.Transport)
	if !ok || tr.MaxIdleConns < 16 || tr.MaxIdleConnsPerHost < 8 {
		t.Fatalf("unexpected transport: %#v", clients[0].Transport)
	}
	for i := 1; i < len(clients); i++ {
		if clients[i] != clients[0] || clients[i].Transport != clients[0].Transport {
			t.Fatalf("worker %d received distinct client/transport", i)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		chunk := strings.Repeat("a", 1<<20)
		for i := 0; i < 33; i++ {
			_, _ = w.Write([]byte(chunk))
		}
	}))
	defer srv.Close()
	b2 := &Backend{Preview: &stubPreviewStore{upstream: preview.Upstream{BaseURL: srv.URL}}, Now: time.Now}
	b2.proxyClientOnce.Do(func() { b2.proxyClient = srv.Client() })
	if _, err := b2.Proxy(context.Background(), "tun_1", "/big", http.MethodGet, nil, nil); err == nil || !strings.Contains(err.Error(), "exceeds 32 MiB") {
		t.Fatalf("expected 32 MiB cap error, got %v", err)
	}
}

func BenchmarkBackendProxy_Pooled(b *testing.B) {
	var newConns atomic.Int64
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	srv.Config.ConnState = func(_ net.Conn, st http.ConnState) {
		if st == http.StateNew {
			newConns.Add(1)
		}
	}
	srv.Start()
	defer srv.Close()
	tr := &http.Transport{MaxIdleConns: 64, MaxIdleConnsPerHost: 16, IdleConnTimeout: 60 * time.Second}
	defer tr.CloseIdleConnections()
	backend := &Backend{Preview: &stubPreviewStore{upstream: preview.Upstream{BaseURL: srv.URL}}, Now: time.Now}
	backend.proxyClientOnce.Do(func() { backend.proxyClient = &http.Client{Transport: tr, Timeout: 15 * time.Second} })
	b.ResetTimer()
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		if _, err := backend.Proxy(context.Background(), "tun_1", "/ping", http.MethodGet, nil, nil); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportMetric(float64(newConns.Load())/float64(b.N), "tcp_conns/op")
}
