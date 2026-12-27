package main

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Refusals are decided before the database, so an unreachable one will do.
func TestSnapshotGCRefusesToDelete(t *testing.T) {
	pool, err := pgxpool.New(t.Context(), "postgres://nobody@127.0.0.1:1/none?connect_timeout=1")
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	app := fiber.New()
	idp := auth.NewMockProvider([]byte("snapshot-gc-secret-32-bytes-long"), "iss", "aud")
	registerSnapshotGCRoute(app, idp, pool)
	issue := func(flags ...string) string {
		tok, err := idp.IssueWithFlags(auth.Principal{ID: "usr_a", Kind: auth.KindHuman, Workspaces: []string{"ws_1"}, ExpiresAt: time.Now().Add(time.Hour)}, flags)
		if err != nil {
			t.Fatal(err)
		}
		return tok
	}
	admin := issue("agent.admin.console")
	for _, tc := range []struct {
		token, body string
		want        int
	}{
		{issue(), `{}`, http.StatusForbidden},
		{admin, `{"dry_run":false}`, http.StatusConflict},
		{admin, `{"dry_run":`, http.StatusBadRequest},
		{admin, ``, http.StatusInternalServerError}, // reaches the database
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/factories/snapshots/gc", strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+tc.token)
		resp, err := app.Test(req, fiber.TestConfig{Timeout: 10 * time.Second})
		if err != nil {
			t.Fatal(err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != tc.want {
			t.Errorf("body %q: status %d, want %d", tc.body, resp.StatusCode, tc.want)
		}
	}
}
