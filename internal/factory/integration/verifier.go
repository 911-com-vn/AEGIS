// Package integration implements F19 webhook ingress, adapters, filter engine,
// delivery ledger, reply outbox and DB admission control (D19.1-D19.10).
//
// Verifier checks provider signatures on the RAW request body with HMAC-SHA256
// and constant-time comparison. There is deliberately NO development default
// secret: an unconfigured secret must fail closed (503 secret_unconfigured).
package integration

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

// Signature schemes supported by webhooks/<name>.yaml (§2.2, §5.1).
const (
	SchemeGitHub           = "github"
	SchemeLinear           = "linear"
	SchemeSlack            = "slack"
	SchemeGitLab           = "gitlab"
	SchemeAzureDevOps      = "azure_devops"
	SchemeJira             = "jira"
	SchemeTeams            = "teams"
	SchemeAegisV1          = "aegis-v1"
	SchemeToken             = "token"
	SchemeURLToken          = "url-token"
	SchemeStandardWebhooks  = "standard-webhooks"
	SchemeStripe            = "stripe"
	SchemeSentry            = "sentry"
	SchemePagerDuty         = "pagerduty"
	SchemeVercel            = "vercel"
)

// Verification errors carry stable machine codes used by the HTTP layer.
var (
	ErrMissingSignature    = errors.New("missing_signature")
	ErrBadSignature        = errors.New("bad_signature")
	ErrTimestampSkew       = errors.New("timestamp_skew")
	ErrSecretUnconfigured  = errors.New("secret_unconfigured")
	ErrUnsupportedScheme   = errors.New("unsupported_signature_scheme")
)

// ErrorCode maps a verifier error to its wire code.
func ErrorCode(err error) string {
	switch {
	case errors.Is(err, ErrMissingSignature):
		return "missing_signature"
	case errors.Is(err, ErrBadSignature):
		return "bad_signature"
	case errors.Is(err, ErrTimestampSkew):
		return "timestamp_skew"
	case errors.Is(err, ErrSecretUnconfigured):
		return "secret_unconfigured"
	case errors.Is(err, ErrUnsupportedScheme):
		return "unsupported_signature_scheme"
	default:
		return "bad_signature"
	}
}

// Verifier verifies one signature scheme against a secret on the raw body.
type Verifier struct {
	Scheme  string
	Secret  []byte
	Now     func() time.Time
	MaxSkew time.Duration // default per scheme (60s linear, 300s slack/standard/stripe)
}

// NewVerifier constructs a fail-closed verifier. An empty secret is an error:
// callers must translate it to 503 secret_unconfigured, never fall back to a
// development secret.
func NewVerifier(scheme string, secret []byte) (*Verifier, error) {
	if len(secret) == 0 {
		return nil, ErrSecretUnconfigured
	}
	switch scheme {
	case SchemeGitHub, SchemeLinear, SchemeSlack,
		SchemeGitLab, SchemeAzureDevOps, SchemeJira, SchemeTeams,
		SchemeAegisV1, SchemeToken, SchemeURLToken, SchemeStandardWebhooks, SchemeStripe,
		SchemeSentry, SchemePagerDuty, SchemeVercel:
	default:
		return nil, fmt.Errorf("%w: %s", ErrUnsupportedScheme, scheme)
	}
	skew := 300 * time.Second
	if scheme == SchemeLinear {
		skew = 60 * time.Second
	}
	return &Verifier{Scheme: scheme, Secret: append([]byte(nil), secret...), MaxSkew: skew, Now: time.Now}, nil
}

// Verify checks headers (and query for url-token) against rawBody.
func (v *Verifier) Verify(headers http.Header, rawBody []byte, query url.Values) error {
	if v == nil || len(v.Secret) == 0 {
		return ErrSecretUnconfigured
	}
	now := time.Now().UTC()
	if v.Now != nil {
		now = v.Now().UTC()
	}
	switch v.Scheme {
	case SchemeGitHub:
		return verifyPrefixedHMAC(headers.Get("X-Hub-Signature-256"), "sha256=", v.Secret, rawBody)
	case SchemeGitLab:
		tok := headers.Get("X-Gitlab-Token")
		if tok == "" {
			return ErrMissingSignature
		}
		if !constantTimeEqual(tok, string(v.Secret)) {
			return ErrBadSignature
		}
		return nil
	case SchemeAzureDevOps:
		return verifyPrefixedHMAC(headers.Get("X-ADO-Signature"), "sha256=", v.Secret, rawBody)
	case SchemeJira:
		return verifyPrefixedHMAC(headers.Get("X-Hub-Signature"), "sha256=", v.Secret, rawBody)
	case SchemeTeams:
		auth := strings.TrimSpace(headers.Get("Authorization"))
		b64 := strings.TrimPrefix(auth, "HMAC ")
		if b64 == auth || b64 == "" {
			return ErrMissingSignature
		}
		mac := hmac.New(sha256.New, v.Secret)
		_, _ = mac.Write(rawBody)
		want := base64.StdEncoding.EncodeToString(mac.Sum(nil))
		if !hmac.Equal([]byte(b64), []byte(want)) {
			return ErrBadSignature
		}
		return nil
	case SchemeAegisV1:
		return verifyPrefixedHMAC(headers.Get("X-AEGIS-Signature"), "v1=", v.Secret, rawBody)
	case SchemePagerDuty:
		return verifyPrefixedHMAC(headers.Get("X-PagerDuty-Signature"), "v1=", v.Secret, rawBody)
	case SchemeSentry:
		if ts := headers.Get("Sentry-Hook-Timestamp"); ts != "" {
			if err := checkUnixSkew(ts, now, v.skew()); err != nil {
				return err
			}
		}
		if !verifyHexHMAC(headers.Get("Sentry-Hook-Signature"), v.Secret, rawBody) {
			return ErrBadSignature
		}
		return nil
	case SchemeVercel:
		if !verifyHexHMAC(headers.Get("x-vercel-signature"), v.Secret, rawBody) {
			return ErrBadSignature
		}
		return nil
	case SchemeToken:
		auth := headers.Get("Authorization")
		if len(auth) < 7 || !strings.EqualFold(auth[:7], "Bearer ") {
			return ErrMissingSignature
		}
		if !constantTimeEqual(auth[7:], string(v.Secret)) {
			return ErrBadSignature
		}
		return nil
	case SchemeURLToken:
		tok := ""
		if query != nil {
			tok = query.Get("token")
		}
		if tok == "" {
			return ErrMissingSignature
		}
		if !constantTimeEqual(tok, string(v.Secret)) {
			return ErrBadSignature
		}
		return nil
	case SchemeLinear:
		sig := headers.Get("Linear-Signature")
		if sig == "" {
			return ErrMissingSignature
		}
		tsRaw, err := linearWebhookTimestamp(rawBody, headers)
		if err != nil {
			return err
		}
		if err := checkUnixSkew(tsRaw, now, v.skew()); err != nil {
			return err
		}
		if !verifyHexHMAC(sig, v.Secret, rawBody) {
			return ErrBadSignature
		}
		return nil
	case SchemeSlack:
		sig := headers.Get("X-Slack-Signature")
		tsRaw := headers.Get("X-Slack-Request-Timestamp")
		if sig == "" || tsRaw == "" {
			return ErrMissingSignature
		}
		if err := checkUnixSkew(tsRaw, now, v.skew()); err != nil {
			return err
		}
		expected := hex.EncodeToString(signHMAC(v.Secret, []byte("v0:"+tsRaw+":"+string(rawBody))))
		if !constantTimeEqual(sig, "v0="+expected) {
			return ErrBadSignature
		}
		return nil
	case SchemeStandardWebhooks:
		msgID := headers.Get("Webhook-Id")
		tsRaw := headers.Get("Webhook-Timestamp")
		sigHeader := headers.Get("Webhook-Signature")
		if msgID == "" || tsRaw == "" || sigHeader == "" {
			return ErrMissingSignature
		}
		if err := checkUnixSkew(tsRaw, now, v.skew()); err != nil {
			return err
		}
		secret := strings.TrimPrefix(string(v.Secret), "whsec_")
		want := base64.StdEncoding.EncodeToString(signHMAC([]byte(secret), []byte(msgID+"."+tsRaw+"."+string(rawBody))))
		for _, part := range strings.Split(sigHeader, " ") {
			kv := strings.SplitN(part, ",", 2)
			if len(kv) == 2 && kv[0] == "v1" && constantTimeEqual(kv[1], want) {
				return nil
			}
		}
		return ErrBadSignature
	case SchemeStripe:
		sigHeader := headers.Get("Stripe-Signature")
		if sigHeader == "" {
			return ErrMissingSignature
		}
		tsRaw, sig := "", ""
		for _, part := range strings.Split(sigHeader, ",") {
			kv := strings.SplitN(strings.TrimSpace(part), "=", 2)
			if len(kv) != 2 {
				continue
			}
			switch kv[0] {
			case "t":
				tsRaw = kv[1]
			case "v1":
				sig = kv[1]
			}
		}
		if tsRaw == "" || sig == "" {
			return ErrMissingSignature
		}
		if err := checkUnixSkew(tsRaw, now, v.skew()); err != nil {
			return err
		}
		want := hex.EncodeToString(signHMAC(v.Secret, []byte(tsRaw+"."+string(rawBody))))
		if !constantTimeEqual(sig, want) {
			return ErrBadSignature
		}
		return nil
	default:
		return ErrUnsupportedScheme
	}
}

// Sign is used by tests and by local emitters; never logs the secret.
func (v *Verifier) Sign(rawBody []byte) string {
	if v == nil || len(v.Secret) == 0 {
		return ""
	}
	switch v.Scheme {
	case SchemeGitHub:
		return "sha256=" + hex.EncodeToString(signHMAC(v.Secret, rawBody))
	case SchemeAegisV1, SchemePagerDuty:
		return "v1=" + hex.EncodeToString(signHMAC(v.Secret, rawBody))
	case SchemeToken:
		return "Bearer " + string(v.Secret)
	case SchemeURLToken:
		return string(v.Secret)
	case SchemeSentry, SchemeVercel:
		return hex.EncodeToString(signHMAC(v.Secret, rawBody))
	default:
		return ""
	}
}

func (v *Verifier) skew() time.Duration {
	if v.MaxSkew > 0 {
		return v.MaxSkew
	}
	if v.Scheme == SchemeLinear {
		return 60 * time.Second
	}
	return 300 * time.Second
}

func signHMAC(secret, msg []byte) []byte {
	mac := hmac.New(sha256.New, secret)
	_, _ = mac.Write(msg)
	return mac.Sum(nil)
}

// constantTimeEqual hashes both inputs before comparison so length differences
// do not create an early exit (and secret length is not leaked).
func constantTimeEqual(got, want string) bool {
	a := sha256.Sum256([]byte(got))
	b := sha256.Sum256([]byte(want))
	return hmac.Equal(a[:], b[:])
}

func verifyHexHMAC(got string, secret, rawBody []byte) bool {
	if got == "" {
		return false
	}
	want := hex.EncodeToString(signHMAC(secret, rawBody))
	return constantTimeEqual(got, want)
}

func verifyPrefixedHMAC(got, prefix string, secret, rawBody []byte) error {
	if got == "" {
		return ErrMissingSignature
	}
	if !strings.HasPrefix(got, prefix) {
		return ErrBadSignature
	}
	want := hex.EncodeToString(signHMAC(secret, rawBody))
	if !constantTimeEqual(got[len(prefix):], want) {
		return ErrBadSignature
	}
	return nil
}

func linearWebhookTimestamp(rawBody []byte, headers http.Header) (string, error) {
	var obj map[string]any
	if err := json.Unmarshal(rawBody, &obj); err == nil {
		if ts, ok := obj["webhookTimestamp"]; ok {
			switch t := ts.(type) {
			case float64:
				return strconv.FormatInt(int64(t), 10), nil
			case json.Number:
				return t.String(), nil
			case string:
				if t != "" {
					return t, nil
				}
			}
		}
	}
	if ts := headers.Get("Linear-Timestamp"); ts != "" {
		return ts, nil
	}
	return "", ErrMissingSignature
}

func checkUnixSkew(raw string, now time.Time, maxSkew time.Duration) error {
	n, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
	if err != nil || n <= 0 {
		return ErrMissingSignature
	}
	// Linear sends milliseconds; other providers send seconds.
	if n > 1e12 {
		n /= 1000
	}
	delta := now.Unix() - n
	if delta < 0 {
		delta = -delta
	}
	if time.Duration(delta)*time.Second > maxSkew {
		return ErrTimestampSkew
	}
	return nil
}

// ---- fail-closed secret resolution (§5.1) ---------------------------------

// SecretConfig reports whether a secret is configured and holds its bytes.
// Value is never serialized, logged or written to the database.
type SecretConfig struct {
	Configured bool
	Value      []byte
}

// BuiltinSecretEnv maps the built-in providers to their env var names.
var BuiltinSecretEnv = map[string]string{
	"github": "AEGIS_GITHUB_WEBHOOK_SECRET",
	"linear": "AEGIS_LINEAR_WEBHOOK_SECRET",
	"slack":  "AEGIS_SLACK_SIGNING_SECRET",
}

// SecretResolver resolves (workspace, source, secretName) from:
//  1. AEGIS_INTEGRATION_SECRETS_FILE (`workspaces.<ws>.<name>`, value or `env:VAR`),
//     hot-reloaded on mtime with a 30s TTL;
//  2. built-in provider env vars;
//  3. custom webhook `secretName` -> AEGIS_SECRET_<secretName>.
//
// Missing or empty secrets always return Configured=false (503 fail-closed).
type SecretResolver struct {
	mu        sync.Mutex
	filePath  string
	custom    string // custom webhook secretName from webhooks/<name>.yaml
	now       func() time.Time
	ttl       time.Duration
	loadedAt  time.Time
	modTime   time.Time
	values    map[string]string // "<ws>\x00<name>" -> secret
	fileValid bool
}

// NewSecretResolver builds a resolver from the current environment.
func NewSecretResolver(filePath, customSecretName string) *SecretResolver {
	return &SecretResolver{
		filePath: filePath,
		custom:   customSecretName,
		now:      time.Now,
		ttl:      30 * time.Second,
	}
}

// Resolve returns the secret for a given workspace and source.
func (r *SecretResolver) Resolve(workspace, source, secretName string) SecretConfig {
	return r.ResolveForConnection(workspace, "", source, secretName)
}

// ResolveForConnection resolves a secret scoped to (workspace, connectionID,
// source, secretName). When connectionID is non-empty, connection-scoped
// secrets in the secrets file or AEGIS_WEBHOOK_SECRET_<CONN> take precedence
// before falling back to workspace-scoped entries; cross-workspace fallback is
// never allowed when connectionID is present without a workspace.
func (r *SecretResolver) ResolveForConnection(workspace, connectionID, source, secretName string) SecretConfig {
	if r == nil {
		return SecretConfig{}
	}
	if connectionID != "" {
		if !IsValidConnectionID(connectionID) || workspace == "" {
			return SecretConfig{}
		}
		if sec, ok := r.fileSecret(workspace, "conn:"+connectionID); ok && sec != "" {
			return SecretConfig{Configured: true, Value: []byte(sec)}
		}
		if v := os.Getenv("AEGIS_WEBHOOK_SECRET_" + normalizeEnvSegment(connectionID)); v != "" {
			return SecretConfig{Configured: true, Value: []byte(v)}
		}
	}
	if workspace != "" {
		if sec, ok := r.fileSecret(workspace, source); ok && sec != "" {
			return SecretConfig{Configured: true, Value: []byte(sec)}
		}
	}
	name := secretName
	if name == "" {
		name = r.custom
	}
	if name != "" && isSafeSecretName(name) {
		if workspace != "" {
			if sec, ok := r.fileSecret(workspace, name); ok && sec != "" {
				return SecretConfig{Configured: true, Value: []byte(sec)}
			}
			if v := os.Getenv("AEGIS_SECRET_" + normalizeEnvSegment(workspace) + "_" + name); v != "" {
				return SecretConfig{Configured: true, Value: []byte(v)}
			}
		}
	}
	if connectionID != "" {
		// Connection-bound webhooks with no connection-specific secret may use
		// workspace-scoped file secret above, or global builtin only if caller
		// has no workspace-specific override; custom global fallback is skipped
		// when workspace-scoped resolution was requested for a connection.
		if envName, ok := BuiltinSecretEnv[source]; ok && r.filePath == "" {
			if v := os.Getenv(envName); v != "" {
				return SecretConfig{Configured: true, Value: []byte(v)}
			}
		}
		return SecretConfig{}
	}
	if envName, ok := BuiltinSecretEnv[source]; ok {
		if v := os.Getenv(envName); v != "" {
			return SecretConfig{Configured: true, Value: []byte(v)}
		}
	}
	if name != "" && isSafeSecretName(name) {
		if v := os.Getenv("AEGIS_SECRET_" + name); v != "" {
			return SecretConfig{Configured: true, Value: []byte(v)}
		}
	}
	return SecretConfig{}
}

func isSafeSecretName(s string) bool {
	if len(s) == 0 || len(s) > 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_') {
			return false
		}
	}
	return true
}

func normalizeEnvSegment(s string) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteByte(c - 'a' + 'A')
		case (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9'):
			b.WriteByte(c)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

func isAllowedSecretEnvRef(varName string) bool {
	for _, prefix := range []string{"AEGIS_SECRET_", "AEGIS_GITHUB_", "AEGIS_LINEAR_", "AEGIS_SLACK_", "AEGIS_WEBHOOK_", "F19_", "WEBHOOK_"} {
		if strings.HasPrefix(varName, prefix) {
			return true
		}
	}
	return false
}

func (r *SecretResolver) fileSecret(workspace, source string) (string, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.filePath == "" {
		return "", false
	}
	now := r.now().UTC()
	if now.Sub(r.loadedAt) < r.ttl {
		return r.values[workspace+"\x00"+source], true
	}
	info, err := os.Stat(r.filePath)
	if err != nil || info.IsDir() {
		r.values = nil
		r.loadedAt = now
		r.fileValid = false
		return "", false
	}
	if r.fileValid && info.ModTime().Equal(r.modTime) {
		r.loadedAt = now
		return r.values[workspace+"\x00"+source], true
	}
	raw, err := os.ReadFile(r.filePath)
	if err != nil {
		r.values = nil
		r.loadedAt = now
		r.fileValid = false
		return "", false
	}
	var doc struct {
		Workspaces map[string]map[string]string `yaml:"workspaces"`
	}
	values := map[string]string{}
	if err := yaml.Unmarshal(raw, &doc); err == nil {
		for ws, entries := range doc.Workspaces {
			for name, val := range entries {
				if strings.HasPrefix(val, "env:") {
					ref := strings.TrimPrefix(val, "env:")
					if isAllowedSecretEnvRef(ref) {
						val = os.Getenv(ref)
					} else {
						val = ""
					}
				}
				if val != "" {
					values[ws+"\x00"+name] = val
				}
			}
		}
	}
	r.values = values
	r.modTime = info.ModTime()
	r.loadedAt = now
	r.fileValid = true
	return values[workspace+"\x00"+source], true
}

// SchemeForSource returns the default signature scheme for built-in providers.
func SchemeForSource(source string) (string, bool) {
	switch source {
	case "github":
		return SchemeGitHub, true
	case "linear":
		return SchemeLinear, true
	case "slack":
		return SchemeSlack, true
	case "gitlab":
		return SchemeGitLab, true
	case "azure_devops":
		return SchemeAzureDevOps, true
	case "jira":
		return SchemeJira, true
	case "teams", "microsoft_teams":
		return SchemeTeams, true
	default:
		return "", false
	}
}

// IsValidSourceName enforces webhooks/<name>.yaml naming (§5.1).
func IsValidSourceName(s string) bool {
	if len(s) < 2 || len(s) > 41 || s == "approvals" {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		ok := (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' || (i > 0 && c == '-')
		if !ok {
			return false
		}
	}
	return s[0] >= 'a' && s[0] <= 'z'
}

// PayloadSHA256 returns the canonical lowercase hex sha256 of the raw body.
func PayloadSHA256(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
