package router

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

// F17-Δ5 #6: Remote OAuth Callback Relay (sign-in-relay-v1).
// Eliminates manual copy-paste of OAuth codes on headless nodes/VPS by
// issuing a short-lived one-time state nonce that binds the user's browser
// callback to a waiting node/provider sign-in session.

var (
	ErrRelayNotFound = errors.New("oauth relay session not found")
	ErrRelayExpired  = errors.New("oauth relay session expired")
	ErrRelayUsed     = errors.New("oauth relay session already completed")
)

type OAuthRelaySession struct {
	State      string    `json:"state"`
	NodeID     string    `json:"node_id"`
	Provider   string    `json:"provider"`
	CreatedAt  time.Time `json:"created_at"`
	ExpiresAt  time.Time `json:"expires_at"`
	Completed  bool      `json:"completed"`
	Code       string    `json:"code,omitempty"`
	Error      string    `json:"error,omitempty"`
}

type OAuthRelayBroker struct {
	mu       sync.Mutex
	ttl      time.Duration
	sessions map[string]OAuthRelaySession
	opsDB    *OpsPGStore
}

func NewOAuthRelayBroker(ttl time.Duration) *OAuthRelayBroker {
	if ttl <= 0 {
		ttl = 5 * time.Minute
	}
	return &OAuthRelayBroker{
		ttl:      ttl,
		sessions: map[string]OAuthRelaySession{},
	}
}

// SetStore attaches Postgres 0024 oauth_relay_sessions persistence.
func (b *OAuthRelayBroker) SetStore(opsDB *OpsPGStore) {
	b.mu.Lock()
	b.opsDB = opsDB
	b.mu.Unlock()
}

func (b *OAuthRelayBroker) Create(nodeID, provider string, now time.Time) (OAuthRelaySession, error) {
	if now.IsZero() {
		now = time.Now()
	}
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return OAuthRelaySession{}, err
	}
	s := OAuthRelaySession{
		State:     hex.EncodeToString(buf),
		NodeID:    nodeID,
		Provider:  provider,
		CreatedAt: now,
		ExpiresAt: now.Add(b.ttl),
	}
	b.mu.Lock()
	b.gcLocked(now)
	b.sessions[s.State] = s
	db := b.opsDB
	b.mu.Unlock()
	if db != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		err := db.CreateOAuthRelaySession(ctx, s)
		cancel()
		if err != nil {
			return OAuthRelaySession{}, err
		}
	}
	return s, nil
}

func (b *OAuthRelayBroker) Complete(state, code, oauthErr string, now time.Time) (OAuthRelaySession, error) {
	if now.IsZero() {
		now = time.Now()
	}
	b.mu.Lock()
	db := b.opsDB
	if db == nil {
		defer b.mu.Unlock()
		s, ok := b.sessions[state]
		if !ok {
			return OAuthRelaySession{}, ErrRelayNotFound
		}
		if now.After(s.ExpiresAt) {
			delete(b.sessions, state)
			return OAuthRelaySession{}, ErrRelayExpired
		}
		if s.Completed {
			return OAuthRelaySession{}, ErrRelayUsed
		}
		s.Completed = true
		s.Code = code
		s.Error = oauthErr
		b.sessions[state] = s
		return s, nil
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := db.CompleteOAuthRelaySession(ctx, state, code, oauthErr, now)
	if err != nil {
		return OAuthRelaySession{}, err
	}
	b.mu.Lock()
	b.sessions[state] = s
	b.mu.Unlock()
	return s, nil
}

// Consume retrieves and removes a completed relay session (one-time read).
func (b *OAuthRelayBroker) Consume(state string, now time.Time) (OAuthRelaySession, error) {
	if now.IsZero() {
		now = time.Now()
	}
	b.mu.Lock()
	db := b.opsDB
	if db == nil {
		defer b.mu.Unlock()
		s, ok := b.sessions[state]
		if !ok {
			return OAuthRelaySession{}, ErrRelayNotFound
		}
		if now.After(s.ExpiresAt) {
			delete(b.sessions, state)
			return OAuthRelaySession{}, ErrRelayExpired
		}
		if s.Completed {
			delete(b.sessions, state)
		}
		return s, nil
	}
	b.mu.Unlock()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s, err := db.ConsumeOAuthRelaySession(ctx, state, now)
	if err != nil {
		b.mu.Lock()
		delete(b.sessions, state)
		b.mu.Unlock()
		return OAuthRelaySession{}, err
	}
	if s.Completed {
		b.mu.Lock()
		delete(b.sessions, state)
		b.mu.Unlock()
	}
	return s, nil
}

func (b *OAuthRelayBroker) gcLocked(now time.Time) {
	for k, v := range b.sessions {
		if now.After(v.ExpiresAt) {
			delete(b.sessions, k)
		}
	}
}

// RegisterOAuthRelayRoutes mounts /api/v1/oauth/relay endpoints and the public
// /oauth/relay/callback browser callback.
func RegisterOAuthRelayRoutes(app *fiber.App, idp auth.IdentityProvider, broker *OAuthRelayBroker) {
	if broker == nil {
		return
	}
	RegisterOAuthRelayRoutesOnAPI(app, app.Group("/api/v1", auth.RequireBearerHandler(idp)), broker)
}

// RegisterOAuthRelayRoutesOnAPI mounts /oauth/relay on an audit-wrapped /api/v1
// router and /oauth/relay/callback on the root app.
func RegisterOAuthRelayRoutesOnAPI(app *fiber.App, api fiber.Router, broker *OAuthRelayBroker) {
	if app == nil || api == nil || broker == nil {
		return
	}
	g := api.Group("/oauth/relay")

	g.Post("/", func(c fiber.Ctx) error {
		var req struct {
			NodeID   string `json:"node_id"`
			Provider string `json:"provider"`
		}
		if err := c.Bind().Body(&req); err != nil || req.Provider == "" {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "provider required"})
		}
		s, err := broker.Create(req.NodeID, req.Provider, time.Now())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		return c.Status(fiber.StatusCreated).JSON(s)
	})

	g.Get("/:state", func(c fiber.Ctx) error {
		s, err := broker.Consume(c.Params("state"), time.Now())
		if err != nil {
			code := fiber.StatusNotFound
			if errors.Is(err, ErrRelayExpired) {
				code = fiber.StatusGone
			}
			return c.Status(code).JSON(fiber.Map{"error": err.Error()})
		}
		return c.JSON(s)
	})

	// Browser callback endpoint validated by unguessable one-time state nonce.
	app.Get("/oauth/relay/callback", func(c fiber.Ctx) error {
		state := c.Query("state")
		code := c.Query("code")
		oauthErr := c.Query("error")
		if state == "" {
			return c.Status(fiber.StatusBadRequest).SendString("missing state")
		}
		if _, err := broker.Complete(state, code, oauthErr, time.Now()); err != nil {
			status := fiber.StatusBadRequest
			if errors.Is(err, ErrRelayExpired) {
				status = fiber.StatusGone
			}
			return c.Status(status).SendString(err.Error())
		}
		return c.SendString("Authorization received. You may close this tab.")
	})
}
