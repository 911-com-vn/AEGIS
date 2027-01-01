package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

const defaultDaytonaBaseURL = "https://app.daytona.io/api"

// DaytonaProvider implements BurstProvider for both Daytona Cloud and
// Enterprise BYOC / Self-Hosted Daytona deployments (configurable BaseURL).
type DaytonaProvider struct {
	APIKey   string
	BaseURL  string
	Snapshot string // optional prebuilt snapshot/template name
	Target   string // optional target region/cluster (e.g. "us", "eu", "byoc-k8s")
	Client   *http.Client
}

// NewDaytonaProviderFromEnv builds a DaytonaProvider when AEGIS_DAYTONA_API_KEY is set.
func NewDaytonaProviderFromEnv() (*DaytonaProvider, error) {
	key := strings.TrimSpace(os.Getenv("AEGIS_DAYTONA_API_KEY"))
	if key == "" {
		return nil, fmt.Errorf("daytona burst provider requires AEGIS_DAYTONA_API_KEY")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("AEGIS_DAYTONA_API_URL")), "/")
	if baseURL == "" {
		baseURL = defaultDaytonaBaseURL
	}
	return &DaytonaProvider{
		APIKey:   key,
		BaseURL:  baseURL,
		Snapshot: strings.TrimSpace(os.Getenv("AEGIS_DAYTONA_SNAPSHOT")),
		Target:   strings.TrimSpace(os.Getenv("AEGIS_DAYTONA_TARGET")),
		Client:   &http.Client{Timeout: 25 * time.Second},
	}, nil
}

func (p *DaytonaProvider) Name() string { return "daytona" }

func (p *DaytonaProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 25 * time.Second}
}

func (p *DaytonaProvider) base() string {
	if strings.TrimSpace(p.BaseURL) != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return defaultDaytonaBaseURL
}

type daytonaSandboxResponse struct {
	ID        string            `json:"id"`
	Name      string            `json:"name"`
	State     string            `json:"state"`
	Target    string            `json:"target"`
	Labels    map[string]string `json:"labels"`
	CreatedAt string            `json:"createdAt"`
}

func (p *DaytonaProvider) Spawn(ctx context.Context, spec BurstSpec) (BurstInstance, error) {
	if spec.Image == "" && p.Snapshot == "" {
		return BurstInstance{}, fmt.Errorf("daytona: either AEGIS_BURST_IMAGE or AEGIS_DAYTONA_SNAPSHOT is required")
	}
	target := p.Target
	if target == "" {
		target = spec.Region
	}
	autoStopMin := max(1, spec.EnvIntOr("AEGIS_BURST_IDLE_EXIT_MS", DefaultBurstIdleExitMS)/60_000)
	payload := map[string]any{
		"name":             spec.Name,
		"target":           target,
		"autoStopInterval": autoStopMin,
		"env":              spec.Env,
		"cpu":              spec.CPUs,
		"memory":           max(1, spec.MemoryMB/1024), // GiB
		"labels": map[string]string{
			"aegis_managed": "true",
			"aegis_node_id": spec.NodeID,
		},
	}
	if p.Snapshot != "" {
		payload["snapshot"] = p.Snapshot
	} else {
		payload["image"] = spec.Image
	}

	raw, err := json.Marshal(payload)
	if err != nil {
		return BurstInstance{}, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.base()+"/sandbox", bytes.NewReader(raw))
	if err != nil {
		return BurstInstance{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient().Do(req)
	if err != nil {
		return BurstInstance{}, fmt.Errorf("daytona spawn request: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return BurstInstance{}, fmt.Errorf("daytona spawn HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var out daytonaSandboxResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return BurstInstance{}, fmt.Errorf("daytona spawn decode: %w", err)
	}
	createdAt, _ := time.Parse(time.RFC3339Nano, out.CreatedAt)
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return BurstInstance{
		ID:        out.ID,
		NodeID:    spec.NodeID,
		Name:      out.Name,
		Provider:  "daytona",
		Region:    out.Target,
		State:     out.State,
		CreatedAt: createdAt,
	}, nil
}

func (p *DaytonaProvider) Destroy(ctx context.Context, instanceID string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, fmt.Sprintf("%s/sandbox/%s?force=true", p.base(), instanceID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("daytona destroy request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("daytona destroy HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return nil
}

func (p *DaytonaProvider) List(ctx context.Context) ([]BurstInstance, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.base()+"/sandbox", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.APIKey)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("daytona list request: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("daytona list HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
	}
	var sandboxes []daytonaSandboxResponse
	if err := json.Unmarshal(respBytes, &sandboxes); err != nil {
		return nil, fmt.Errorf("daytona list decode: %w", err)
	}
	out := make([]BurstInstance, 0, len(sandboxes))
	for _, s := range sandboxes {
		if s.Labels["aegis_managed"] != "true" {
			continue // Never touch non-AEGIS sandboxes
		}
		createdAt, _ := time.Parse(time.RFC3339Nano, s.CreatedAt)
		out = append(out, BurstInstance{
			ID:        s.ID,
			NodeID:    s.Labels["aegis_node_id"],
			Name:      s.Name,
			Provider:  "daytona",
			Region:    s.Target,
			State:     s.State,
			CreatedAt: createdAt,
		})
	}
	return out, nil
}

// EnvIntOr parses an integer value from spec.Env with a safe fallback.
func (s BurstSpec) EnvIntOr(key string, def int) int {
	if s.Env == nil {
		return def
	}
	raw := strings.TrimSpace(s.Env[key])
	if raw == "" {
		return def
	}
	var n int
	if _, err := fmt.Sscanf(raw, "%d", &n); err == nil && n > 0 {
		return n
	}
	return def
}
