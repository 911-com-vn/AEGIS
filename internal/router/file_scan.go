package router

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// DF-18: Pluggable malware file scanner + runtime-assembled EICAR self-check
// (inspired by Dify core/file_scan/base.py).

const (
	ScanStatusClean       = "clean"
	ScanStatusInfected    = "infected"
	ScanStatusUnavailable = "unavailable"

	defaultFileScanMaxRespBytes = 1 << 20 // 1 MiB
	defaultFileScanTimeout      = 15 * time.Second
)

// ScanTarget describes one uploaded file awaiting malware scanning.
type ScanTarget struct {
	Name        string
	ContentType string
	Content     []byte
}

// ScanVerdict is always returned by FileScanner.Scan (never panics or breaks a batch).
type ScanVerdict struct {
	Status     string `json:"status"` // clean | infected | unavailable
	Problem    string `json:"problem,omitempty"`
	Message    string `json:"message,omitempty"`
	ExternalID string `json:"external_id,omitempty"`
}

// FileScanner abstracts an optional malware-scanning backend.
type FileScanner interface {
	Scan(ctx context.Context, target ScanTarget) ScanVerdict
	Check(ctx context.Context) error
}

// EICARTestContent assembles the standard harmless antivirus test string at
// runtime so antivirus software does not quarantine the Go source file.
func EICARTestContent() []byte {
	return []byte("X5O!P%@AP[4\\PZX54(P^)7CC)7}" + "$EICAR-STANDARD-ANTIVIRUS-" + "TEST-FILE!$H+H*")
}

// HTTPFileScanner is a generic REST malware scanner adapter (opt-in via AEGIS_FILE_SCAN_URL).
// It posts JSON metadata + raw content, refuses redirects, enforces timeouts,
// and bounds response reads via redact.ReadBounded (DIFY-SEC-08 / R40).
type HTTPFileScanner struct {
	Endpoint string
	APIKey   string
	Client   *http.Client
}

func NewHTTPFileScanner(endpoint, apiKey string) *HTTPFileScanner {
	return &HTTPFileScanner{
		Endpoint: strings.TrimSpace(endpoint),
		APIKey:   strings.TrimSpace(apiKey),
		Client: &http.Client{
			Timeout:   defaultFileScanTimeout,
			Transport: redact.SafeTransport(nil),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}
}

func (s *HTTPFileScanner) Scan(ctx context.Context, target ScanTarget) ScanVerdict {
	if s == nil || s.Endpoint == "" {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "unconfigured"}
	}
	client := s.Client
	if client == nil {
		client = &http.Client{
			Timeout:   defaultFileScanTimeout,
			Transport: redact.SafeTransport(nil),
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	}
	req, err := http.NewRequestWithContext(
		redact.WithSensitiveHTTPLog(ctx),
		http.MethodPost,
		s.Endpoint,
		bytes.NewReader(target.Content),
	)
	if err != nil {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "invalid_request"}
	}
	if target.ContentType != "" {
		req.Header.Set("Content-Type", target.ContentType)
	} else {
		req.Header.Set("Content-Type", "application/octet-stream")
	}
	req.Header.Set("X-File-Name", target.Name)
	if s.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+s.APIKey)
	}

	resp, err := redact.DoSensitiveHTTP(client, req)
	if err != nil {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "network"}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "auth"}
	}
	if resp.StatusCode == http.StatusTooManyRequests || resp.StatusCode == http.StatusPaymentRequired {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "quota"}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: fmt.Sprintf("http_%d", resp.StatusCode)}
	}

	body, err := redact.ReadBounded(resp.Body, defaultFileScanMaxRespBytes)
	if err != nil {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "response_too_large"}
	}
	var out struct {
		Status     string `json:"status"`
		Infected   bool   `json:"infected"`
		Message    string `json:"message"`
		ExternalID string `json:"external_id"`
	}
	if err := json.Unmarshal(body, &out); err != nil {
		return ScanVerdict{Status: ScanStatusUnavailable, Problem: "invalid_response"}
	}
	if out.Infected || strings.EqualFold(out.Status, ScanStatusInfected) {
		return ScanVerdict{Status: ScanStatusInfected, Message: out.Message, ExternalID: out.ExternalID}
	}
	if strings.EqualFold(out.Status, ScanStatusClean) || (out.Status == "" && !out.Infected) {
		return ScanVerdict{Status: ScanStatusClean, ExternalID: out.ExternalID}
	}
	return ScanVerdict{Status: ScanStatusUnavailable, Problem: "invalid_response", Message: out.Message}
}

func (s *HTTPFileScanner) Check(ctx context.Context) error {
	return CheckFileScanner(ctx, s)
}

// CheckFileScanner verifies a FileScanner using the EICAR test string and a
// benign sample.
func CheckFileScanner(ctx context.Context, scanner FileScanner) error {
	if scanner == nil {
		return fmt.Errorf("file scanner unconfigured")
	}
	samples := []struct {
		name     string
		content  []byte
		expected string
	}{
		{"eicar-test.txt", EICARTestContent(), ScanStatusInfected},
		{"clean-test.txt", []byte("AEGIS file scan connectivity check.\n"), ScanStatusClean},
	}
	for _, sample := range samples {
		v := scanner.Scan(ctx, ScanTarget{
			Name:        sample.name,
			ContentType: "text/plain",
			Content:     sample.content,
		})
		if v.Status == ScanStatusUnavailable {
			return fmt.Errorf("scanner unavailable for %s: %s", sample.name, v.Problem)
		}
		if v.Status != sample.expected {
			return fmt.Errorf("scanner returned %s for %s, expected %s", v.Status, sample.name, sample.expected)
		}
	}
	return nil
}

var globalFileScanner atomic.Value // stores FileScanner

// SetFileScanner registers the optional gateway-wide malware scanner.
func SetFileScanner(scanner FileScanner) {
	if scanner == nil {
		globalFileScanner.Store(fileScannerHolder{})
		return
	}
	globalFileScanner.Store(fileScannerHolder{s: scanner})
}

type fileScannerHolder struct{ s FileScanner }

// CurrentFileScanner returns the configured FileScanner, or nil when disabled.
func CurrentFileScanner() FileScanner {
	v, ok := globalFileScanner.Load().(fileScannerHolder)
	if !ok {
		return nil
	}
	return v.s
}
