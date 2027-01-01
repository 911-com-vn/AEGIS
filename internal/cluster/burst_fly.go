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
	"sync"
	"sync/atomic"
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

// FlyCell defines one Fly.io App + Region shard for multi-cell scaling (50..1000+
// machines without hitting single-app placement queues or regional limits).
type FlyCell struct {
	AppName     string
	Region      string
	MaxMachines int
}

// ParseFlyCells parses AEGIS_FLY_CELLS formatted as:
//
//	app1:region1:max1,app2:region2:max2,...
//
// Region and max are optional (e.g. "app1:sin,app2:hkg:25").
func ParseFlyCells(raw, defaultRegion string) []FlyCell {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	cells := make([]FlyCell, 0, len(parts))
	for _, entry := range parts {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		fields := strings.Split(entry, ":")
		app := strings.TrimSpace(fields[0])
		if app == "" {
			continue
		}
		region := defaultRegion
		if len(fields) >= 2 && strings.TrimSpace(fields[1]) != "" {
			region = strings.TrimSpace(fields[1])
		}
		maxM := 25
		if len(fields) >= 3 {
			if n, err := strconv.Atoi(strings.TrimSpace(fields[2])); err == nil && n > 0 {
				maxM = n
			}
		}
		cells = append(cells, FlyCell{AppName: app, Region: region, MaxMachines: maxM})
	}
	return cells
}

// FlyMachinesProvider implements BurstProvider using the Fly.io Machines REST
// API (Firecracker microVMs with auto_destroy: true for true scale-to-zero).
// Supports both single-app (AEGIS_FLY_APP) and multi-cell/multi-region sharding
// (AEGIS_FLY_CELLS) transparently.
type FlyMachinesProvider struct {
	AppName  string
	Cells    []FlyCell
	Token    string
	BaseURL  string
	CPUKind  string // "shared" | "performance"
	Client   *http.Client
	nextCell atomic.Uint64
}

// NewFlyMachinesProviderFromEnv builds a FlyMachinesProvider when AEGIS_FLY_API_TOKEN
// and either AEGIS_FLY_CELLS or AEGIS_FLY_APP are set.
func NewFlyMachinesProviderFromEnv() (*FlyMachinesProvider, error) {
	tok := strings.TrimSpace(os.Getenv("AEGIS_FLY_API_TOKEN"))
	if tok == "" {
		return nil, fmt.Errorf("fly burst provider requires AEGIS_FLY_API_TOKEN")
	}
	defaultRegion := envStrDefault("AEGIS_BURST_REGION", DefaultBurstRegion)
	cells := ParseFlyCells(os.Getenv("AEGIS_FLY_CELLS"), defaultRegion)
	app := strings.TrimSpace(os.Getenv("AEGIS_FLY_APP"))
	if len(cells) == 0 && app == "" {
		return nil, fmt.Errorf("fly burst provider requires AEGIS_FLY_APP or AEGIS_FLY_CELLS")
	}
	if app == "" && len(cells) > 0 {
		app = cells[0].AppName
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
		Cells:   cells,
		Token:   tok,
		BaseURL: baseURL,
		CPUKind: cpuKind,
		Client:  newBurstHTTPClient(60 * time.Second),
	}, nil
}

func (p *FlyMachinesProvider) Name() string { return "fly" }

func (p *FlyMachinesProvider) httpClient() *http.Client {
	if p.Client != nil {
		return p.Client
	}
	return newBurstHTTPClient(60 * time.Second)
}

func (p *FlyMachinesProvider) effectiveCells() []FlyCell {
	if len(p.Cells) > 0 {
		return p.Cells
	}
	if p.AppName != "" {
		return []FlyCell{{AppName: p.AppName}}
	}
	return nil
}

func (p *FlyMachinesProvider) isMultiCell() bool {
	return len(p.Cells) > 1
}

func (p *FlyMachinesProvider) pickCell(defaultRegion string) FlyCell {
	cells := p.effectiveCells()
	if len(cells) == 0 {
		return FlyCell{AppName: p.AppName, Region: defaultRegion}
	}
	idx := (p.nextCell.Add(1) - 1) % uint64(len(cells))
	cell := cells[idx]
	if cell.Region == "" {
		cell.Region = defaultRegion
	}
	return cell
}

func (p *FlyMachinesProvider) encodeInstanceID(appName, machineID string) string {
	if p.isMultiCell() && appName != "" {
		return appName + "/" + machineID
	}
	return machineID
}

func (p *FlyMachinesProvider) decodeInstanceID(instanceID string) (appName, machineID string) {
	if idx := strings.IndexByte(instanceID, '/'); idx > 0 {
		return instanceID[:idx], instanceID[idx+1:]
	}
	if p.AppName != "" {
		return p.AppName, instanceID
	}
	if len(p.Cells) > 0 {
		return p.Cells[0].AppName, instanceID
	}
	return "", instanceID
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
	cell := p.pickCell(spec.Region)
	region := cell.Region
	if region == "" {
		region = spec.Region
	}
	body := map[string]any{
		"name":   spec.Name,
		"region": region,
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
				"aegis_cell":    cell.AppName,
			},
		},
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return BurstInstance{}, err
	}
	endpoint := fmt.Sprintf("%s/apps/%s/machines", p.base(), cell.AppName)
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
		ID:        p.encodeInstanceID(cell.AppName, out.ID),
		NodeID:    spec.NodeID,
		Name:      out.Name,
		Provider:  "fly",
		Region:    out.Region,
		State:     out.State,
		CreatedAt: createdAt,
	}, nil
}

func (p *FlyMachinesProvider) Destroy(ctx context.Context, instanceID string) error {
	appName, machineID := p.decodeInstanceID(instanceID)
	endpoint := fmt.Sprintf("%s/apps/%s/machines/%s?force=true", p.base(), appName, machineID)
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

func (p *FlyMachinesProvider) listCell(ctx context.Context, appName string) ([]BurstInstance, error) {
	endpoint := fmt.Sprintf("%s/apps/%s/machines", p.base(), appName)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+p.Token)
	resp, err := p.httpClient().Do(req)
	if err != nil {
		return nil, fmt.Errorf("fly list(%s) request: %w", appName, err)
	}
	defer resp.Body.Close()
	respBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 512*1024))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, flyHTTPStatusErr("list("+appName+")", resp, respBytes)
	}
	var machines []flyMachineResponse
	if err := json.Unmarshal(respBytes, &machines); err != nil {
		return nil, fmt.Errorf("fly list(%s) decode: %w", appName, err)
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
			ID:        p.encodeInstanceID(appName, m.ID),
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

func (p *FlyMachinesProvider) List(ctx context.Context) ([]BurstInstance, error) {
	cells := p.effectiveCells()
	if len(cells) <= 1 {
		appName := p.AppName
		if len(cells) == 1 {
			appName = cells[0].AppName
		}
		return p.listCell(ctx, appName)
	}

	var (
		mu       sync.Mutex
		wg       sync.WaitGroup
		merged   []BurstInstance
		firstErr error
		okCells  int
	)
	for _, cell := range cells {
		wg.Add(1)
		go func(app string) {
			defer wg.Done()
			items, err := p.listCell(ctx, app)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				return
			}
			okCells++
			merged = append(merged, items...)
		}(cell.AppName)
	}
	wg.Wait()
	if okCells == 0 && firstErr != nil {
		return nil, firstErr
	}
	return merged, nil
}
