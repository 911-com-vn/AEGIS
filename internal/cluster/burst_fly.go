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

const defaultFlyMachinesBaseURL = "https://api.machines.dev/v1"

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
		Client:  &http.Client{Timeout: 20 * time.Second},
	}, nil
}

func (p *FlyMachinesProvider) Name() string { return "fly" }

func (p *FlyMachinesProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return &http.Client{Timeout: 20 * time.Second}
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
		return BurstInstance{}, fmt.Errorf("fly spawn HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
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
	if resp.StatusCode == http.StatusNotFound {
		return nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("fly destroy HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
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
		return nil, fmt.Errorf("fly list HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(respBytes)))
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
