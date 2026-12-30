package github

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// AppAuth mints and caches GitHub App installation access tokens using stdlib
// RS256 JWT signing (F19 follow-up replacing static personal tokens).
type AppAuth struct {
	AppID          string
	InstallationID string
	PrivateKey     *rsa.PrivateKey
	BaseURL        string
	Transport      Transport
	Now            func() time.Time

	mu        sync.Mutex
	cachedTok string
	expiresAt time.Time
}

// NewAppAuthFromEnv constructs AppAuth when AEGIS_GITHUB_APP_ID,
// AEGIS_GITHUB_INSTALLATION_ID, and AEGIS_GITHUB_APP_PRIVATE_KEY (or _PATH)
// are configured. Returns (nil, nil) when unset.
func NewAppAuthFromEnv() (*AppAuth, error) {
	appID := strings.TrimSpace(os.Getenv("AEGIS_GITHUB_APP_ID"))
	instID := strings.TrimSpace(os.Getenv("AEGIS_GITHUB_INSTALLATION_ID"))
	if appID == "" || instID == "" {
		return nil, nil
	}
	rawKey := os.Getenv("AEGIS_GITHUB_APP_PRIVATE_KEY")
	if rawKey == "" {
		if p := strings.TrimSpace(os.Getenv("AEGIS_GITHUB_APP_PRIVATE_KEY_PATH")); p != "" {
			b, err := os.ReadFile(p)
			if err != nil {
				return nil, fmt.Errorf("github app key: %w", err)
			}
			rawKey = string(b)
		}
	}
	key, err := parseRSAPrivateKeyPEM([]byte(strings.ReplaceAll(rawKey, `\n`, "\n")))
	if err != nil {
		return nil, err
	}
	return &AppAuth{
		AppID:          appID,
		InstallationID: instID,
		PrivateKey:     key,
		BaseURL:        "https://api.github.com",
	}, nil
}

func parseRSAPrivateKeyPEM(data []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, errors.New("github app key: invalid PEM")
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	pkcs8, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("github app key: parse: %w", err)
	}
	rk, ok := pkcs8.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("github app key: not an RSA private key")
	}
	return rk, nil
}

// SignAppJWT signs a short-lived (9-minute) RS256 GitHub App JWT.
func (a *AppAuth) SignAppJWT(now time.Time) (string, error) {
	if a == nil || a.PrivateKey == nil || a.AppID == "" {
		return "", errors.New("github app auth not configured")
	}
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims, err := json.Marshal(map[string]any{
		"iat": now.Add(-60 * time.Second).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": a.AppID,
	})
	if err != nil {
		return "", err
	}
	pld := base64.RawURLEncoding.EncodeToString(claims)
	signingInput := hdr + "." + pld
	sum := sha256.Sum256([]byte(signingInput))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.PrivateKey, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(sig), nil
}

// Token returns a cached installation access token, refreshing when within 60s
// of expiry.
func (a *AppAuth) Token(ctx context.Context) (string, error) {
	nowFn := a.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn().UTC()

	a.mu.Lock()
	if a.cachedTok != "" && now.Add(60*time.Second).Before(a.expiresAt) {
		tok := a.cachedTok
		a.mu.Unlock()
		return tok, nil
	}
	a.mu.Unlock()

	jwtTok, err := a.SignAppJWT(now)
	if err != nil {
		return "", err
	}
	instID := strings.TrimSpace(a.InstallationID)
	if instID == "" || strings.ContainsAny(instID, `/\?#`) || strings.Contains(instID, "..") {
		return "", errors.New("github app installation id invalid")
	}
	base := strings.TrimRight(a.BaseURL, "/")
	if base == "" {
		base = "https://api.github.com"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		fmt.Sprintf("%s/app/installations/%s/access_tokens", base, url.PathEscape(instID)), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+jwtTok)
	req.Header.Set("Accept", "application/vnd.github+json")
	var resp *http.Response
	if a.Transport != nil {
		resp, err = a.Transport.Do(req)
	} else {
		var hc *http.Client
		hc, err = newSafeGitHubHTTPClient(base, 10*time.Second)
		if err != nil {
			return "", err
		}
		resp, err = redact.DoSensitiveHTTP(hc, req)
	}
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("github app token http %d: %s", resp.StatusCode, string(body))
	}
	var out struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := json.Unmarshal(body, &out); err != nil || out.Token == "" {
		return "", fmt.Errorf("github app token response invalid")
	}
	a.mu.Lock()
	a.cachedTok = out.Token
	a.expiresAt = out.ExpiresAt
	a.mu.Unlock()
	return out.Token, nil
}
