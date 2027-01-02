package observability

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/cluster"
)

func TestDispatcherTelegramSlackWebhookDedupAndResolve(t *testing.T) {
	var mu sync.Mutex
	var tgCalls, slackCalls, whCalls []string
	var lastWhSig string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		switch {
		case strings.Contains(r.URL.Path, "/botTOKEN/sendMessage"):
			tgCalls = append(tgCalls, string(body))
		case r.URL.Path == "/slack":
			slackCalls = append(slackCalls, string(body))
		case r.URL.Path == "/webhook":
			whCalls = append(whCalls, string(body))
			lastWhSig = r.Header.Get("X-Aegis-Signature-256")
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	now := time.Date(2027, 1, 2, 11, 0, 0, 0, time.UTC)
	phase := 0
	provider := func(_ context.Context) ([]cluster.AnomalyItem, []cluster.NodeStatus, []cluster.RunRecord) {
		switch phase {
		case 0:
			// Initial tick: node online
			return nil, []cluster.NodeStatus{{NodeID: "node_linux_instabox1_01", Online: true, ActiveLoad: 1, LastHeartbeat: now}}, nil
		case 1:
			// Tick 2 & 3: node dropped offline
			return nil, nil, []cluster.RunRecord{{RunID: "run_x", NodeID: "node_linux_instabox1_01", Status: cluster.RunOrphaned, UpdatedAt: now}}
		default:
			// Tick 4: node back online -> incident resolves
			return nil, []cluster.NodeStatus{{NodeID: "node_linux_instabox1_01", Online: true, ActiveLoad: 0, LastHeartbeat: now}}, nil
		}
	}

	store := NewMemoryStore()
	cfg := AlertConfig{
		TelegramBotToken: "TOKEN",
		TelegramChatID:   "12345",
		TelegramAPIBase:  srv.URL,
		SlackWebhookURL:  srv.URL + "/slack",
		WebhookURL:       srv.URL + "/webhook",
		WebhookSecret:    "s3cr3t",
		Cooldown:         5 * time.Minute,
	}
	d := NewDispatcher(cfg, store, provider, srv.Client())
	d.now = func() time.Time { return now }

	// Tick 0: baseline online -> 0 alerts
	if err := d.Tick(context.Background()); err != nil {
		t.Fatalf("tick 0: %v", err)
	}
	if len(tgCalls) != 0 || len(slackCalls) != 0 || len(whCalls) != 0 {
		t.Fatalf("expected 0 alerts on healthy baseline")
	}

	// Tick 1: node drops -> 1 ALERT to all 3 channels
	phase = 1
	now = now.Add(30 * time.Second)
	if err := d.Tick(context.Background()); err != nil {
		t.Fatalf("tick 1: %v", err)
	}
	if len(tgCalls) != 1 || len(slackCalls) != 1 || len(whCalls) != 1 {
		t.Fatalf("expected 1 alert per channel, got tg=%d slack=%d wh=%d", len(tgCalls), len(slackCalls), len(whCalls))
	}
	if !strings.Contains(tgCalls[0], "AEGIS ALERT") || !strings.Contains(tgCalls[0], "INFRA") {
		t.Fatalf("unexpected telegram body: %s", tgCalls[0])
	}
	mac := hmac.New(sha256.New, []byte("s3cr3t"))
	mac.Write([]byte(whCalls[0]))
	wantSig := "sha256=" + hex.EncodeToString(mac.Sum(nil))
	if lastWhSig != wantSig {
		t.Fatalf("webhook signature = %q, want %q", lastWhSig, wantSig)
	}

	// Tick 2 (within cooldown): node still offline -> NO duplicate alert!
	now = now.Add(30 * time.Second)
	if err := d.Tick(context.Background()); err != nil {
		t.Fatalf("tick 2: %v", err)
	}
	if len(tgCalls) != 1 || len(slackCalls) != 1 || len(whCalls) != 1 {
		t.Fatalf("expected cooldown dedup, got tg=%d slack=%d wh=%d", len(tgCalls), len(slackCalls), len(whCalls))
	}

	// Tick 3: node recovers -> 1 RESOLVED notification to all 3 channels
	phase = 2
	now = now.Add(30 * time.Second)
	if err := d.Tick(context.Background()); err != nil {
		t.Fatalf("tick 3: %v", err)
	}
	if len(tgCalls) != 2 || len(slackCalls) != 2 || len(whCalls) != 2 {
		t.Fatalf("expected RESOLVED on all 3 channels, got tg=%d slack=%d wh=%d", len(tgCalls), len(slackCalls), len(whCalls))
	}
	if !strings.Contains(slackCalls[1], "AEGIS RESOLVED") {
		t.Fatalf("expected RESOLVED message on slack, got: %s", slackCalls[1])
	}
}
