package observability

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/redact"
)

const (
	DefaultAlertInterval = 30 * time.Second
	DefaultAlertCooldown = 5 * time.Minute
)

// AlertConfig configures outbound push alerting channels (Telegram, Slack,
// and optional HMAC-signed generic webhook).
type AlertConfig struct {
	TelegramBotToken string
	TelegramChatID   string
	TelegramAPIBase  string // defaults to https://api.telegram.org
	SlackWebhookURL  string
	WebhookURL       string
	WebhookSecret    string
	Cooldown         time.Duration
	Interval         time.Duration
}

// AlertConfigFromEnv reads alert channel settings from process env.
func AlertConfigFromEnv() AlertConfig {
	cooldown := DefaultAlertCooldown
	if raw := strings.TrimSpace(os.Getenv("AEGIS_ALERT_COOLDOWN_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec > 0 {
			cooldown = time.Duration(sec) * time.Second
		}
	}
	interval := DefaultAlertInterval
	if raw := strings.TrimSpace(os.Getenv("AEGIS_ALERT_INTERVAL_SEC")); raw != "" {
		if sec, err := strconv.Atoi(raw); err == nil && sec >= 5 {
			interval = time.Duration(sec) * time.Second
		}
	}
	return AlertConfig{
		TelegramBotToken: strings.TrimSpace(os.Getenv("AEGIS_ALERT_TELEGRAM_BOT_TOKEN")),
		TelegramChatID:   strings.TrimSpace(os.Getenv("AEGIS_ALERT_TELEGRAM_CHAT_ID")),
		TelegramAPIBase:  strings.TrimSpace(os.Getenv("AEGIS_ALERT_TELEGRAM_API_BASE")),
		SlackWebhookURL:  strings.TrimSpace(os.Getenv("AEGIS_ALERT_SLACK_WEBHOOK_URL")),
		WebhookURL:       strings.TrimSpace(os.Getenv("AEGIS_ALERT_WEBHOOK_URL")),
		WebhookSecret:    strings.TrimSpace(os.Getenv("AEGIS_ALERT_WEBHOOK_SECRET")),
		Cooldown:         cooldown,
		Interval:         interval,
	}
}

// HasChannels reports whether at least one outbound alert sink is configured.
func (c AlertConfig) HasChannels() bool {
	return (c.TelegramBotToken != "" && c.TelegramChatID != "") ||
		c.SlackWebhookURL != "" ||
		c.WebhookURL != ""
}

// SnapshotProvider supplies live fleet state on each evaluation tick.
type SnapshotProvider func(ctx context.Context) (anomalies []cluster.AnomalyItem, nodes []cluster.NodeStatus, recentRuns []cluster.RunRecord)

// Dispatcher periodically evaluates RCA incidents, persists them, and pushes
// deduplicated ALERT / RESOLVED notifications to Telegram, Slack, and Webhooks.
type Dispatcher struct {
	cfg      AlertConfig
	store    IncidentStore
	provider SnapshotProvider
	client   *http.Client
	now      func() time.Time

	mu               sync.Mutex
	previouslyOnline map[string]cluster.NodeStatus
}

func NewDispatcher(cfg AlertConfig, store IncidentStore, provider SnapshotProvider, client *http.Client) *Dispatcher {
	if cfg.Cooldown <= 0 {
		cfg.Cooldown = DefaultAlertCooldown
	}
	if cfg.Interval <= 0 {
		cfg.Interval = DefaultAlertInterval
	}
	if cfg.TelegramAPIBase == "" {
		cfg.TelegramAPIBase = "https://api.telegram.org"
	}
	if store == nil {
		store = NewMemoryStore()
	}
	if client == nil {
		client = redact.NewSSRFSafeHTTPClientWithAllowedLoopback(10*time.Second, nil)
	}
	return &Dispatcher{
		cfg:              cfg,
		store:            store,
		provider:         provider,
		client:           client,
		now:              func() time.Time { return time.Now().UTC() },
		previouslyOnline: make(map[string]cluster.NodeStatus),
	}
}

// Run starts the periodic evaluation loop until ctx is canceled.
func (d *Dispatcher) Run(ctx context.Context) {
	t := time.NewTicker(d.cfg.Interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			tickCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			if err := d.Tick(tickCtx); err != nil {
				log.Printf("observability: alert tick failed: %v", err)
			}
			cancel()
		}
	}
}

// Tick runs one correlation, persistence, and notification cycle.
func (d *Dispatcher) Tick(ctx context.Context) error {
	if d.provider == nil {
		return nil
	}
	now := d.now().UTC()
	anomalies, nodes, recentRuns := d.provider(ctx)

	d.mu.Lock()
	prevCopy := make(map[string]cluster.NodeStatus, len(d.previouslyOnline))
	for k, v := range d.previouslyOnline {
		prevCopy[k] = v
	}
	d.mu.Unlock()

	incidents := CorrelateIncidents(CorrelateInputs{
		Anomalies:        anomalies,
		Nodes:            nodes,
		PreviouslyOnline: prevCopy,
		RecentRuns:       recentRuns,
		Now:              now,
	})

	// Keep all nodes ever seen online in previouslyOnline so a node that stays
	// offline across multiple ticks remains an open incident (deduped by cooldown)
	// until it actually reconnects and triggers RESOLVED.
	d.mu.Lock()
	for _, n := range nodes {
		if n.Online {
			d.previouslyOnline[n.NodeID] = n
		}
	}
	d.mu.Unlock()

	activeFPs := make(map[string]bool, len(incidents))
	for _, inc := range incidents {
		activeFPs[inc.Fingerprint] = true
		saved, isNew, err := d.store.UpsertOpen(ctx, inc)
		if err != nil {
			log.Printf("observability: upsert incident %s failed: %v", inc.Fingerprint, err)
			continue
		}
		if !d.cfg.HasChannels() {
			continue
		}
		shouldNotify := isNew || saved.NotifiedAt == nil || now.Sub(*saved.NotifiedAt) >= d.cfg.Cooldown
		if saved.Status == StatusAcked {
			shouldNotify = false
		}
		if shouldNotify {
			if d.deliver(ctx, "ALERT", saved) {
				_ = d.store.MarkNotified(ctx, saved.ID, now)
			}
		}
	}

	resolved, err := d.store.ResolveMissing(ctx, activeFPs, now)
	if err != nil {
		return err
	}
	if d.cfg.HasChannels() {
		for _, rec := range resolved {
			d.deliver(ctx, "RESOLVED", rec)
		}
	}
	return nil
}

func (d *Dispatcher) deliver(ctx context.Context, eventKind string, rec IncidentRecord) bool {
	var wg sync.WaitGroup
	var mu sync.Mutex
	anyOK := false

	if d.cfg.TelegramBotToken != "" && d.cfg.TelegramChatID != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := d.sendTelegram(ctx, eventKind, rec); err != nil {
				log.Printf("observability: telegram alert failed (%s): %v", rec.ID, err)
			} else {
				mu.Lock()
				anyOK = true
				mu.Unlock()
			}
		}()
	}
	if d.cfg.SlackWebhookURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := d.sendSlack(ctx, eventKind, rec); err != nil {
				log.Printf("observability: slack alert failed (%s): %v", rec.ID, err)
			} else {
				mu.Lock()
				anyOK = true
				mu.Unlock()
			}
		}()
	}
	if d.cfg.WebhookURL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := d.sendWebhook(ctx, eventKind, rec); err != nil {
				log.Printf("observability: webhook alert failed (%s): %v", rec.ID, err)
			} else {
				mu.Lock()
				anyOK = true
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return anyOK
}

func formatAlertText(eventKind string, rec IncidentRecord) string {
	icon := "⚠️"
	if eventKind == "RESOLVED" {
		icon = "✅"
	} else if rec.Severity == cluster.AnomalySeverityCritical {
		icon = "🚨"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s [AEGIS %s] %s\n", icon, eventKind, rec.Title)
	fmt.Fprintf(&b, "• Severity: %s | Root Cause Layer: %s (conf=%.0f%%)\n", strings.ToUpper(rec.Severity), strings.ToUpper(string(rec.RootCauseLayer)), rec.Confidence*100)
	if rec.NodeID != "" {
		fmt.Fprintf(&b, "• Node: %s\n", rec.NodeID)
	}
	if rec.RunID != "" {
		fmt.Fprintf(&b, "• Sample Run: %s\n", rec.RunID)
	}
	fmt.Fprintf(&b, "• Root Cause: %s\n", rec.RootCauseSummary)
	if eventKind != "RESOLVED" && rec.SuggestedAction != "" {
		fmt.Fprintf(&b, "• Action: %s\n", rec.SuggestedAction)
	}
	fmt.Fprintf(&b, "• Incident ID: %s (occurrences=%d)", rec.ID, rec.OccurrenceCount)
	return b.String()
}

func (d *Dispatcher) sendTelegram(ctx context.Context, eventKind string, rec IncidentRecord) error {
	endpoint := strings.TrimRight(d.cfg.TelegramAPIBase, "/") + "/bot" + d.cfg.TelegramBotToken + "/sendMessage"
	body, err := json.Marshal(map[string]any{
		"chat_id":                  d.cfg.TelegramChatID,
		"text":                     formatAlertText(eventKind, rec),
		"disable_web_page_preview": true,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("telegram HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *Dispatcher) sendSlack(ctx context.Context, eventKind string, rec IncidentRecord) error {
	body, err := json.Marshal(map[string]any{
		"text": formatAlertText(eventKind, rec),
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.cfg.SlackWebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("slack HTTP %d", resp.StatusCode)
	}
	return nil
}

func (d *Dispatcher) sendWebhook(ctx context.Context, eventKind string, rec IncidentRecord) error {
	body, err := json.Marshal(map[string]any{
		"event":    strings.ToLower(eventKind),
		"source":   "aegis.observability",
		"incident": rec,
	})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, d.cfg.WebhookURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	if d.cfg.WebhookSecret != "" {
		mac := hmac.New(sha256.New, []byte(d.cfg.WebhookSecret))
		mac.Write(body)
		req.Header.Set("X-Aegis-Signature-256", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	resp, err := d.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return fmt.Errorf("webhook HTTP %d", resp.StatusCode)
	}
	return nil
}
