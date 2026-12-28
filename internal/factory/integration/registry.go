package integration

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"
)

// Attribution headers required on every F19 outbound call (D19.9).
const (
	HeaderWorkItem           = "X-AEGIS-Work-Item"
	HeaderAuthorityChainHash = "X-AEGIS-Authority-Chain-Hash"
)

var (
	ErrNotImplemented       = errors.New("not_implemented")
	ErrUnknownSource        = errors.New("unknown_source")
	ErrDisabledSource       = errors.New("source_disabled")
	ErrOutboundUnconfigured = errors.New("outbound_token_unconfigured")
	ErrOutboundSSRFBlocked  = errors.New("outbound_ssrf_blocked")
)

var (
	defaultOutboundClientOnce sync.Once
	defaultOutboundClient     *http.Client
)

func isBlockedOutboundIP(ip net.IP) bool {
	if ip == nil {
		return true
	}
	if v4 := ip.To4(); v4 != nil {
		if v4[0] == 10 || v4[0] == 127 || v4[0] == 0 || v4[0] >= 224 {
			return true
		}
		if v4[0] == 169 && v4[1] == 254 {
			return true
		}
		if v4[0] == 172 && v4[1] >= 16 && v4[1] <= 31 {
			return true
		}
		if v4[0] == 192 && v4[1] == 168 {
			return true
		}
		if v4[0] == 100 && v4[1] >= 64 && v4[1] <= 127 {
			return true
		}
		return false
	}
	low := strings.ToLower(ip.String())
	return ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
		ip.IsPrivate() || ip.IsUnspecified() || ip.IsMulticast() ||
		strings.HasPrefix(low, "fc") || strings.HasPrefix(low, "fd")
}

func safeOutboundDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	if lowerHost == "" || lowerHost == "localhost" || strings.HasSuffix(lowerHost, ".localhost") ||
		strings.HasSuffix(lowerHost, ".local") || strings.HasSuffix(lowerHost, ".internal") {
		return nil, fmt.Errorf("%w: internal hostname %q", ErrOutboundSSRFBlocked, host)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}
	if ip := net.ParseIP(host); ip != nil {
		if isBlockedOutboundIP(ip) {
			return nil, fmt.Errorf("%w: blocked ip %s", ErrOutboundSSRFBlocked, ip.String())
		}
		return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
	}
	addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
	if err != nil || len(addrs) == 0 {
		return nil, fmt.Errorf("%w: dns resolution failed", ErrOutboundSSRFBlocked)
	}
	for _, a := range addrs {
		if isBlockedOutboundIP(a.IP) {
			return nil, fmt.Errorf("%w: resolves to blocked ip %s", ErrOutboundSSRFBlocked, a.IP.String())
		}
	}
	return dialer.DialContext(ctx, network, net.JoinHostPort(addrs[0].IP.String(), port))
}

func getDefaultOutboundClient() *http.Client {
	defaultOutboundClientOnce.Do(func() {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.DialContext = safeOutboundDialContext
		defaultOutboundClient = &http.Client{
			Transport: tr,
			Timeout:   10 * time.Second,
			// Never follow redirects on outbound calls carrying Authorization Bearer tokens.
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		}
	})
	return defaultOutboundClient
}

// Event is the normalized representation of one inbound webhook delivery.
// EventKind is canonical "<provider>.<event>" (§5.2).
type Event struct {
	Source      string          `json:"source"`
	Provider    string          `json:"provider"`
	EventKind   string          `json:"event_kind"`
	Action      string          `json:"action"`
	DeliveryID  string          `json:"delivery_id"`
	Data        json.RawMessage `json:"data"`
	Thread      *ReplyTarget    `json:"thread,omitempty"`
	Merged      bool            `json:"merged,omitempty"`
	WebhookName string          `json:"webhook_name,omitempty"`
}

// EventName returns the canonical event without the provider prefix, used by
// ValidateFilter / Match.
func (e Event) EventName() string {
	if i := strings.IndexByte(e.EventKind, '.'); i >= 0 {
		return e.EventKind[i+1:]
	}
	return e.EventKind
}

// ReplyTarget identifies the originating issue / PR / Slack thread.
type ReplyTarget struct {
	Source      string `json:"source"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Kind        string `json:"kind,omitempty"` // issue|pr|thread
	Repo        string `json:"repo,omitempty"`
	Number      int    `json:"number,omitempty"`
	IssueID     string `json:"issue,omitempty"`
	Channel     string `json:"channel,omitempty"`
	ThreadTS    string `json:"thread_ts,omitempty"`
	TeamID      string `json:"team_id,omitempty"`
}

// OutboundMessage is a comment/reply posted back to the source system.
type OutboundMessage struct {
	Body    string            `json:"body"`
	Kind    string            `json:"kind,omitempty"`
	Headers map[string]string `json:"headers,omitempty"`
}

// Adapter is the F19 provider interface (spec §3). v1 ships github, linear,
// slack and custom webhooks; other providers return ErrNotImplemented.
type Adapter interface {
	Source() string
	Verify(headers http.Header, rawBody []byte, secret []byte) bool
	Normalize(rawBody []byte) (Event, error)
	Reply(ctx context.Context, t ReplyTarget, m OutboundMessage) (string, error)
}

// CustomWebhookConfig comes from webhooks/<name>.yaml (§2.2).
type CustomWebhookConfig struct {
	Name             string `yaml:"name" json:"name"`
	AuthMode         string `yaml:"authMode" json:"auth_mode"`
	SignatureScheme  string `yaml:"signatureScheme" json:"signature_scheme"`
	SecretName       string `yaml:"secretName" json:"secret_name"`
	DeliveryIDHeader string `yaml:"deliveryIdHeader" json:"delivery_id_header"`
	Enabled          *bool  `yaml:"enabled" json:"enabled"`
}

// IsEnabled defaults to true when omitted.
func (c CustomWebhookConfig) IsEnabled() bool { return c.Enabled == nil || *c.Enabled }

// OutboundTransport is the narrow HTTP seam for outbound provider calls.
type OutboundTransport interface {
	Do(*http.Request) (*http.Response, error)
}

// OutboundHTTP enforces D19.9 on every outbound call: body passes through
// internal/redact and attribution headers are attached. It is shared by all
// adapters and by the GitHub PR client (F20).
type OutboundHTTP struct {
	Transport     OutboundTransport
	BaseURL       string // optional test override for provider API roots
	Now           func() time.Time
	Timeout       time.Duration
	TokenResolver func(ctx context.Context, workspaceID, source, targetScope string) (string, bool)
}

func resolveOutboundToken(ctx context.Context, out *OutboundHTTP, workspaceID, source, targetScope string, envKeys ...string) string {
	if out != nil && out.TokenResolver != nil && workspaceID != "" {
		tok, ok := out.TokenResolver(ctx, workspaceID, source, targetScope)
		if !ok {
			return ""
		}
		return tok
	}
	return envToken(envKeys...)
}

func (o *OutboundHTTP) client() OutboundTransport {
	if o != nil && o.Transport != nil {
		return o.Transport
	}
	// When an operator or E2E harness explicitly configures BaseURL to a
	// loopback stub (via loopbackAPIBase / AEGIS_INTEGRATION_API_BASE_URL),
	// allow dialing ONLY that exact host:port while still blocking redirects
	// and all other loopback/private/metadata SSRF targets.
	if o != nil && strings.TrimSpace(o.BaseURL) != "" {
		if u, err := url.Parse(strings.TrimSpace(o.BaseURL)); err == nil && u.Host != "" {
			host := strings.ToLower(u.Hostname())
			if host == "127.0.0.1" || host == "localhost" || host == "::1" {
				allowedAddr := net.JoinHostPort(u.Hostname(), u.Port())
				if u.Port() == "" {
					if strings.EqualFold(u.Scheme, "https") {
						allowedAddr = net.JoinHostPort(u.Hostname(), "443")
					} else {
						allowedAddr = net.JoinHostPort(u.Hostname(), "80")
					}
				}
				tr := http.DefaultTransport.(*http.Transport).Clone()
				tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
					if strings.EqualFold(addr, allowedAddr) {
						return (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext(ctx, network, addr)
					}
					return safeOutboundDialContext(ctx, network, addr)
				}
				timeout := o.Timeout
				if timeout <= 0 {
					timeout = 10 * time.Second
				}
				return &http.Client{
					Transport: tr,
					Timeout:   timeout,
					CheckRedirect: func(*http.Request, []*http.Request) error {
						return http.ErrUseLastResponse
					},
				}
			}
		}
	}
	return getDefaultOutboundClient()
}

// Do sends a JSON request after redacting the serialized body and adding the
// attribution headers. Never logs the token or body.
func (o *OutboundHTTP) Do(ctx context.Context, method, rawURL, token string, body any, workItemID, authorityChain string, extra map[string]string) (*http.Response, error) {
	var payload []byte
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		payload = b
	}
	// D19.9 / F19-F3: DLP / PII + secret redaction on every outbound body (fail closed).
	if len(payload) > 0 {
		var generic any
		if err := json.Unmarshal(payload, &generic); err == nil {
			clean, rerr := redactValueStrict(generic)
			if rerr != nil {
				return nil, rerr
			}
			payload, _ = json.Marshal(clean)
		} else {
			s, _, rerr := ScrubOutbound(string(payload))
			if rerr != nil {
				return nil, rerr
			}
			payload = []byte(s)
		}
	}
	req, err := http.NewRequestWithContext(ctx, method, rawURL, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	req.Header.Set(HeaderWorkItem, workItemID)
	req.Header.Set(HeaderAuthorityChainHash, AuthorityChainHash(authorityChain))
	for k, v := range extra {
		req.Header.Set(k, v)
	}
	return o.client().Do(req)
}

// AuthorityChainHash returns the stable SHA-256 hex of the authority chain
// string (or JSON array). Empty chain hashes to the SHA-256 of "".
func AuthorityChainHash(chain string) string {
	sum := sha256.Sum256([]byte(chain))
	return hex.EncodeToString(sum[:])
}

// RedactOutbound applies internal/redact + extended provider DLP to a
// plain-text reply body.
func RedactOutbound(body string) (string, int) {
	clean, n, err := ScrubOutbound(body)
	if err != nil {
		return "", 0
	}
	return clean, n
}

// redactValueStrict recursively scrubs every string in a JSON value tree.
func redactValueStrict(v any) (any, error) {
	switch t := v.(type) {
	case string:
		clean, _, err := ScrubOutbound(t)
		if err != nil {
			return nil, err
		}
		return clean, nil
	case []any:
		out := make([]any, len(t))
		for i, item := range t {
			clean, err := redactValueStrict(item)
			if err != nil {
				return nil, err
			}
			out[i] = clean
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(t))
		for k, item := range t {
			clean, err := redactValueStrict(item)
			if err != nil {
				return nil, err
			}
			out[k] = clean
		}
		return out, nil
	default:
		return v, nil
	}
}

// Registry resolves inbound sources to v1 adapters.
type Registry struct {
	mu       sync.RWMutex
	builtin  map[string]Adapter
	custom   map[string]CustomWebhookConfig
	outbound *OutboundHTTP
}

// NewRegistry builds the v1 adapter registry. custom configurations are
// derived from active definition snapshots (webhooks/<name>.yaml).
func NewRegistry(outbound *OutboundHTTP, customs map[string]CustomWebhookConfig) *Registry {
	r := &Registry{
		builtin:  map[string]Adapter{},
		custom:   map[string]CustomWebhookConfig{},
		outbound: outbound,
	}
	r.builtin["github"] = &GitHubAdapter{outbound: outbound}
	r.builtin["linear"] = &LinearAdapter{outbound: outbound}
	r.builtin["slack"] = &SlackAdapter{outbound: outbound}
	r.builtin["gitlab"] = &GitLabAdapter{outbound: outbound}
	r.builtin["azure_devops"] = &ADOAdapter{outbound: outbound}
	r.builtin["teams"] = &TeamsAdapter{outbound: outbound}
	r.builtin["microsoft_teams"] = r.builtin["teams"]
	r.builtin["jira"] = &JiraAdapter{outbound: outbound}
	for name, cfg := range customs {
		if cfg.Name == "" {
			cfg.Name = name
		}
		r.custom[name] = cfg
	}
	return r
}

// SetCustom updates the custom webhook configuration after a definition apply.
func (r *Registry) SetCustom(name string, cfg CustomWebhookConfig) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg.Name == "" {
		cfg.Name = name
	}
	r.custom[name] = cfg
}

// Custom returns one custom webhook config.
func (r *Registry) Custom(name string) (CustomWebhookConfig, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	cfg, ok := r.custom[name]
	return cfg, ok
}

// CustomConfigs returns a snapshot of all custom webhook configs.
func (r *Registry) CustomConfigs() map[string]CustomWebhookConfig {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]CustomWebhookConfig, len(r.custom))
	for k, v := range r.custom {
		out[k] = v
	}
	return out
}

// Get resolves an adapter for source. Planned-but-unimplemented providers
// return ErrNotImplemented explicitly (D19.5), never a silent no-op.
func (r *Registry) Get(source string) (Adapter, error) {
	if a, ok := r.builtin[source]; ok {
		return a, nil
	}
	if cfg, ok := r.Custom(source); ok {
		if !cfg.IsEnabled() {
			return nil, ErrDisabledSource
		}
		scheme := cfg.SignatureScheme
		if cfg.AuthMode == "token" || cfg.AuthMode == "" {
			scheme = SchemeToken
		} else if cfg.AuthMode == "url-token" {
			scheme = SchemeURLToken
		} else if scheme == "" {
			scheme = SchemeAegisV1
		}
		return &CustomAdapter{name: source, scheme: scheme, cfg: cfg, outbound: r.outbound}, nil
	}
	return nil, ErrUnknownSource
}

func jsonString(obj map[string]any, key string) string {
	v, ok := obj[key]
	if !ok || v == nil {
		return ""
	}
	switch t := v.(type) {
	case string:
		return t
	case float64:
		return fmt.Sprintf("%.0f", t)
	default:
		return fmt.Sprint(t)
	}
}

func jsonInt(obj map[string]any, key string) int {
	v, ok := obj[key]
	if !ok || v == nil {
		return 0
	}
	switch t := v.(type) {
	case float64:
		return int(t)
	case int:
		return t
	case string:
		n, _ := strconvAtoi(t)
		return n
	default:
		return 0
	}
}

func strconvAtoi(s string) (int, error) {
	var n int
	_, err := fmt.Sscanf(s, "%d", &n)
	return n, err
}

func jsonMap(v any) map[string]any {
	switch t := v.(type) {
	case map[string]any:
		return t
	case json.RawMessage:
		var m map[string]any
		_ = json.Unmarshal(t, &m)
		return m
	case []byte:
		var m map[string]any
		_ = json.Unmarshal(t, &m)
		return m
	default:
		return nil
	}
}

// JSONString / JSONMap are exported helpers for router header/delivery parsing.
func JSONString(obj map[string]any, key string) string { return jsonString(obj, key) }
func JSONMap(v any) map[string]any                    { return jsonMap(v) }

func envToken(keys ...string) string {
	for _, k := range keys {
		if v := os.Getenv(k); v != "" {
			return v
		}
	}
	return ""
}
