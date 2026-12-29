package router

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/redis/go-redis/v9"

	"github.com/aegis/aegis/internal/auth"
)

type secretLeakingLocker struct{}

func (secretLeakingLocker) Acquire(context.Context, string, string, string) (RefreshLease, error) {
	return nil, errors.New("dial tcp: address redis://:SUPER_SECRET_REDIS_PW@127.0.0.1:6379/1: too many colons in address")
}

func TestOAuthRefreshErrorNeverLeaksRedisCredentials(t *testing.T) {
	// 1. Direct RedisRefreshLocker.Acquire must never leak password in returned error.
	badClient := redis.NewClient(&redis.Options{
		Addr:        "redis://:DIRECT_SECRET_PW@127.0.0.1:6379/1",
		DialTimeout: 100 * time.Millisecond,
		MaxRetries:  0,
	})
	defer func() { _ = badClient.Close() }()
	rl := &RedisRefreshLocker{Client: badClient, Timeout: 200 * time.Millisecond}
	_, err := rl.Acquire(context.Background(), "oauth", "github", "default")
	if !errors.Is(err, ErrRefreshLeaseUnavailable) {
		t.Fatalf("expected ErrRefreshLeaseUnavailable, got %v", err)
	}
	if strings.Contains(err.Error(), "DIRECT_SECRET_PW") || strings.Contains(err.Error(), "redis://") {
		t.Fatalf("RedisRefreshLocker leaked credentials in error: %v", err)
	}

	// 2. HTTP POST /api/v1/oauth/proxy/tokens/:provider/refresh must never echo raw locker errors.
	app := fiber.New()
	api := app.Group("/api/v1", func(c fiber.Ctx) error {
		c.Locals("auth.principal", auth.Principal{
			ID:         "usr_admin",
			Kind:       auth.KindHuman,
			Flags:      []string{"agent.admin.console"},
			Workspaces: []string{"ws_default"},
		})
		return c.Next()
	})
	RegisterSystemWiringRoutes(api, SystemWiringDeps{
		OAuthProxy:         NewOAuthProxyStore(),
		OAuthRefreshLocker: secretLeakingLocker{},
	})

	req := httptest.NewRequest(
		http.MethodPost,
		"/api/v1/oauth/proxy/tokens/github/refresh",
		bytes.NewBufferString(`{"account_id":"acc1","access_token":"gho_fresh","expires_in_seconds":300}`),
	)
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("refresh request failed: %v", err)
	}
	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != http.StatusConflict {
		t.Fatalf("expected 409, got %d body=%s", resp.StatusCode, string(body))
	}
	if strings.Contains(string(body), "SUPER_SECRET_REDIS_PW") || strings.Contains(string(body), "redis://") {
		t.Fatalf("HTTP refresh error leaked Redis credentials: %s", string(body))
	}
}
