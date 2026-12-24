package router

import (
	"sync"
	"time"
)

// F17-Δ7 #50: Centralized OAuth proxy token store (mirrors OpenBot
// `mcp-oauth-proxy-store.ts` / `google-token-broker.ts`) so nodes request
// fresh tokens from the gateway instead of refreshing independently.

type ProxyOAuthToken struct {
	Server      string    `json:"server"`
	AccountID   string    `json:"account_id"`
	AccessToken string    `json:"access_token"`
	ExpiresAt   time.Time `json:"expires_at"`
}

type OAuthProxyStore struct {
	mu     sync.RWMutex
	tokens map[string]ProxyOAuthToken // server + ":" + accountID
}

func NewOAuthProxyStore() *OAuthProxyStore {
	return &OAuthProxyStore{tokens: map[string]ProxyOAuthToken{}}
}

func (s *OAuthProxyStore) Put(tok ProxyOAuthToken) {
	s.mu.Lock()
	s.tokens[tok.Server+":"+tok.AccountID] = tok
	s.mu.Unlock()
}

func (s *OAuthProxyStore) GetFresh(server, accountID string, skew time.Duration, now time.Time) (ProxyOAuthToken, bool) {
	if now.IsZero() {
		now = time.Now()
	}
	s.mu.RLock()
	tok, ok := s.tokens[server+":"+accountID]
	s.mu.RUnlock()
	if !ok {
		return ProxyOAuthToken{}, false
	}
	if !tok.ExpiresAt.IsZero() && now.Add(skew).After(tok.ExpiresAt) {
		return ProxyOAuthToken{}, false
	}
	return tok, true
}
