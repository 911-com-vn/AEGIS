package cluster

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

const defaultFlyMachinesBaseURL = "https://api.machines.dev/v1"

// newBurstHTTPClient returns an HTTP client tuned for 10..1000+ parallel burst
// API calls (Go's default MaxIdleConnsPerHost=2 forces constant TLS handshakes).
func newBurstHTTPClient(timeout time.Duration) *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 32
	tr.IdleConnTimeout = 90 * time.Second
	return &http.Client{
		Timeout:   timeout,
		Transport: tr,
	}
}

func parseRetryAfter(hdr string) time.Duration {
	hdr = strings.TrimSpace(hdr)
	if hdr == "" {
		return 0
	}
	if secs, err := strconv.Atoi(hdr); err == nil && secs > 0 {
		return time.Duration(secs) * time.Second
	}
	if t, err := http.ParseTime(hdr); err == nil {
		if d := time.Until(t); d > 0 {
			return d
		}
	}
	return 0
}

func flyHTTPStatusErr(op string, resp *http.Response, body []byte) error {
	msg := strings.TrimSpace(string(body))
	switch resp.StatusCode {
	case http.StatusTooManyRequests, http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return &BurstRateLimitError{
			StatusCode: resp.StatusCode,
			RetryAfter: parseRetryAfter(resp.Header.Get("Retry-After")),
			Msg:        fmt.Sprintf("fly %s: %s", op, msg),
		}
	default:
		return fmt.Errorf("fly %s HTTP %d: %s", op, resp.StatusCode, msg)
	}
}

// FlyMachinesProvider implements BurstProvider using the Fly.io Machines REST
// API (Firecracker microVMs with auto_destroy: true for true scale-to-zero).
type FlyMachinesProvider struct {
	AppName string
	Token   string
	BaseURL string
	CPUKind string // "shared" | "performance"
	Client  *http.Client
}

// NewFlyMachinesProviderFromEnv builds a FlyMachinesProvider when AEGIS_FLY_APP
// and AEGIS_FLY_API_TOKEN are set.
func NewFlyMachinesProviderFromEnv() (*FlyMachinesProvider, error) {
	app := strings.TrimSpace(os.Getenv("AEGIS_FLY_APP"))
	tok := strings.TrimSpace(os.Getenv("AEGIS_FLY_API_TOKEN"))
	if app == "" || tok == "" {
		return nil, fmt.Errorf("fly burst provider requires AEGIS_FLY_APP and AEGIS_FLY_API_TOKEN")
	}
	baseURL := strings.TrimRight(strings.TrimSpace(os.Getenv("AEGIS_FLY_API_URL")), "/")
	if baseURL == "" {
		baseURL = defaultFlyMachinesBaseURL
	}
	cpuKind := strings.TrimSpace(os.Getenv("AEGIS_FLY_CPU_KIND"))
	if cpuKind == "" {
		cpuKind = "performance"
	}
	return &FlyMachinesProvider{
		AppName: app,
		Token:   tok,
		BaseURL: baseURL,
		CPUKind: cpuKind,
		Client:  newBurstHTTPClient(25 * time.Second),
	}, nil
}

func (p *FlyMachinesProvider) Name() string { return "fly" }

func (p *FlyMachinesProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return newBurstHTTPClient(25 * time.Second)
}

func (p *FlyMachinesProvider) base() string {
	if strings.TrimSpace(p.BaseURL) != "" {
		return strings.TrimRight(p.BaseURL, "/")
	}
	return defaultFlyMachinesBaseURL
}

type flyMachineResponse struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	State     string `json:"state"`
	Region    string `json:"region"`
	CreatedAt string `json:"created_at"`
	Config    struct {
		Env      map[string]string `json:"env"`
		Metadata map[string]string `json:"metadata"`
	} `json:"config"`
}

func (p *FlyMachinesProvider) Spawn(ctx context.Context, spec BurstSpec) (BurstInstance, error) {
	if spec.Image == "" {
		return BurstInstance{}, fmt.Errorf("fly: AEGIS_BURST_IMAGE is required")
	}
	cpuKind := p.CPUKind
	if cpuKind == "" {
		cpuKind = "performance"
	}
	body := map[string]any{
		"name":   spec.Name,
		"region": spec.Region,
		"config": map[string]any{
			"image":        spec.Image,
			"auto_destroy": true,
			"restart":      map[string]any{"policy": "no"},
			"guest": map[string]any{
				"cpu_kind":  cpuKind,
				"cpus":      spec.CPUs,
				"memory_mb": spec.MemoryMB,
			},
			"env": spec.Env,
			"metadata": map[string]string{
				"aegis_managed": "true",
				"aegis_node_id": spec.NodeID,
			},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return BurstInstance{}, err
	}
	endpoint := fmt.Sprintf("%s/apps/%s/machines", p.base(), p.AppName)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return BurstInstance{}, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	req.Header.Set("Content-Type", "application/json")

	resp, err := p.httpClient().Do(req)
	if err != nil {
		return BurstInstance{}, fmt.Errorf("fly spawn request: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 64*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return BurstInstance{}, flyHTTPStatusErr("spawn", resp, respBytes)
	}
	var out flyMachineResponse
	if err := json.Unmarshal(respBytes, &out); err != nil {
		return BurstInstance{}, fmt.Errorf("fly spawn decode: %w", err)
	}
	createdAt, _ := time.Parse(time.RFC3339Nano, out.CreatedAt)
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}
	return BurstInstance{
		ID:        out.ID,
		NodeID:    spec.NodeID,
		Name:      out.Name,
		Provider:  "fly",
		Region:    out.Region,
		State:     out.State,
		CreatedAt: createdAt,
	}, nil
}

func (p *FlyMachinesProvider) Destroy(ctx context.Context, instanceID string) error {
	endpoint := fmt.Sprintf("%s/apps/%s/machines/%s?force=true", p.base(), p.AppName, instanceID)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, endpoint, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return fmt.Errorf("fly destroy request: %w", err)
	}
	defer resp.Body.Close()
	// 404 (not found) and 412 (failed_precondition: already destroying/destroyed)
	// are idempotent successes for Destroy.
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusPreconditionFailed {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return flyHTTPStatusErr("destroy", resp, b)
	}
	return nil
}

func (p *FlyMachinesProvider) List(ctx context.Context) ([]BurstInstance, error) {
	endpoint := fmt.Sprintf("%s/apps/%s/machines", p.base(), p.AppName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fly list request: %w", err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, flyHTTPStatusErr("list", resp, respBytes)
	}
	var machines []flyMachineResponse
	if err := json.Unmarshal(respBytes, &machines); err != nil {
		return nil, fmt.Errorf("fly list decode: %w", err)
	}
	out := make([]BurstInstance, 0, len(machines))
	for _, m := range machines {
		if m.Config.Metadata["aegis_managed"] != "true" {
			continue // Never touch non-AEGIS machines in the same Fly app
		}
		nodeID := m.Config.Metadata["aegis_node_id"]
		if nodeID == "" {
			nodeID = m.Config.Env["AEGIS_NODE_ID"]
		}
		createdAt, _ := time.Parse(time.RFC3339Nano, m.CreatedAt)
		out = append(out, BurstInstance{
			ID:        m.ID,
			NodeID:    nodeID,
			Name:      m.Name,
			Provider:  "fly",
			Region:    m.Region,
			State:     m.State,
			CreatedAt: createdAt,
		})
	}
	return out, nil
}
