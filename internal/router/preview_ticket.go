package router

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

const (
	// PreviewTicketCookieName holds the HttpOnly scoped ticket after the initial ?ticket= redirect.
	PreviewTicketCookieName = "aegis_preview_ticket"
	// DefaultPreviewTicketTTL is the short-lived lifetime of an embedded preview ticket.
	DefaultPreviewTicketTTL = 120 * time.Second
	maxPreviewTicketTTL     = 300 * time.Second
	minPreviewTicketTTL     = 30 * time.Second
)

// PreviewTicketClaims binds a preview ticket to a single artifact, principal, and workspace.
type PreviewTicketClaims struct {
	ArtID       string `json:"art_id"`
	PrincipalID string `json:"principal_id"`
	WorkspaceID string `json:"workspace_id"`
	Exp         int64  `json:"exp"`
	JTI         string `json:"jti"`
}

var (
	previewSecretMu   sync.RWMutex
	previewSecretOnce sync.Once
	previewSecretKey  []byte
)

func getPreviewTicketSecret() []byte {
	previewSecretMu.RLock()
	k := previewSecretKey
	previewSecretMu.RUnlock()
	if len(k) > 0 {
		return k
	}
	previewSecretOnce.Do(func() {
		if env := strings.TrimSpace(os.Getenv("AEGIS_PREVIEW_TICKET_SECRET")); env != "" {
			previewSecretMu.Lock()
			previewSecretKey = []byte(env)
			previewSecretMu.Unlock()
			return
		}
		buf := make([]byte, 32)
		_, _ = rand.Read(buf)
		log.Printf("router: WARNING AEGIS_PREVIEW_TICKET_SECRET unset - using ephemeral preview ticket key")
		previewSecretMu.Lock()
		previewSecretKey = buf
		previewSecretMu.Unlock()
	})
	previewSecretMu.RLock()
	defer previewSecretMu.RUnlock()
	return previewSecretKey
}

// SetPreviewTicketSecret overrides the HMAC signing key (for tests or startup config).
func SetPreviewTicketSecret(secret []byte) {
	previewSecretMu.Lock()
	defer previewSecretMu.Unlock()
	previewSecretKey = append([]byte(nil), secret...)
}

func newTicketJTI() string {
	var buf [8]byte
	_, _ = rand.Read(buf[:])
	return hex.EncodeToString(buf[:])
}

// IssuePreviewTicket signs a short-lived HMAC-SHA256 preview ticket.
func IssuePreviewTicket(artID, principalID, workspaceID string, ttl time.Duration, now time.Time) (string, time.Time, error) {
	if strings.TrimSpace(artID) == "" || strings.TrimSpace(principalID) == "" {
		return "", time.Time{}, errors.New("preview ticket: art_id and principal_id required")
	}
	if ttl <= 0 {
		ttl = DefaultPreviewTicketTTL
	}
	if ttl < minPreviewTicketTTL {
		ttl = minPreviewTicketTTL
	}
	if ttl > maxPreviewTicketTTL {
		ttl = maxPreviewTicketTTL
	}
	exp := now.UTC().Add(ttl)
	claims := PreviewTicketClaims{
		ArtID:       strings.TrimSpace(artID),
		PrincipalID: strings.TrimSpace(principalID),
		WorkspaceID: strings.TrimSpace(workspaceID),
		Exp:         exp.Unix(),
		JTI:         newTicketJTI(),
	}
	payload, err := json.Marshal(claims)
	if err != nil {
		return "", time.Time{}, err
	}
	enc := base64.RawURLEncoding.EncodeToString(payload)
	mac := hmac.New(sha256.New, getPreviewTicketSecret())
	_, _ = mac.Write([]byte(enc))
	sig := base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
	return enc + "." + sig, exp, nil
}

// VerifyPreviewTicket validates signature, expiration, and artifact binding.
func VerifyPreviewTicket(token, expectedArtID string, now time.Time) (PreviewTicketClaims, error) {
	var zero PreviewTicketClaims
	parts := strings.SplitN(strings.TrimSpace(token), ".", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return zero, errors.New("preview ticket: malformed")
	}
	mac := hmac.New(sha256.New, getPreviewTicketSecret())
	_, _ = mac.Write([]byte(parts[0]))
	wantSig := mac.Sum(nil)
	gotSig, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || !hmac.Equal(gotSig, wantSig) {
		return zero, errors.New("preview ticket: invalid signature")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return zero, errors.New("preview ticket: invalid encoding")
	}
	var claims PreviewTicketClaims
	if err := json.Unmarshal(raw, &claims); err != nil {
		return zero, errors.New("preview ticket: invalid payload")
	}
	if claims.ArtID == "" || claims.ArtID != expectedArtID {
		return zero, errors.New("preview ticket: artifact mismatch")
	}
	if now.UTC().Unix() >= claims.Exp {
		return zero, errors.New("preview ticket: expired")
	}
	return claims, nil
}

// f21IssuePreviewTicket mints a short-lived ticket after checking the exact same
// artifact scope rules enforced by f21PreviewProxy.
func f21IssuePreviewTicket(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	if deps.Previews == nil {
		return f21Err(http.StatusServiceUnavailable, "preview_unavailable")
	}
	artID := c.Params("art_id")
	art, err := deps.Previews.GetArtifact(c.Context(), artID)
	if err != nil || art.ID == "" || art.ID != artID {
		return f21Err(http.StatusNotFound, "artifact_not_found")
	}
	c.Locals("audit.workspace_id", art.WorkspaceID)
	switch art.Scope {
	case "private":
		if p.ID != art.CreatorID && !f21IsAdmin(p) {
			return f21Err(http.StatusForbidden, "forbidden")
		}
	case "team":
		if !p.HasWorkspaceAccess(art.WorkspaceID) {
			return f21Err(http.StatusNotFound, "not_found")
		}
	case "public":
		if !art.Published {
			return f21Err(http.StatusForbidden, "forbidden")
		}
	default:
		return f21Err(http.StatusForbidden, "forbidden")
	}
	var body struct {
		TTLSeconds int `json:"ttl_seconds"`
	}
	_ = c.Bind().Body(&body)
	ttl := DefaultPreviewTicketTTL
	if body.TTLSeconds > 0 {
		ttl = time.Duration(body.TTLSeconds) * time.Second
	}
	tok, exp, err := IssuePreviewTicket(art.ID, p.ID, art.WorkspaceID, ttl, deps.Now())
	if err != nil {
		return f21Err(http.StatusInternalServerError, "ticket_issue_failed")
	}
	if claims, verr := VerifyPreviewTicket(tok, art.ID, deps.Now()); verr == nil {
		_ = currentPreviewTicketStore().Register(c.Context(), claims.JTI, art.ID, time.Until(exp))
	}
	f21Audit(deps, c, p, art.WorkspaceID, "preview.ticket.issue", "ok", art.ID)
	return c.JSON(fiber.Map{
		"ticket":      tok,
		"preview_url": "/preview/" + art.ID + "/?ticket=" + tok,
		"expires_at":  exp.Format(time.RFC3339Nano),
	})
}

// f21RevokePreviewTicket revokes an issued preview ticket JTI (admin-only).
func f21RevokePreviewTicket(c fiber.Ctx, deps F21Deps) error {
	p, err := f21Principal(c)
	if err != nil {
		return err
	}
	if !f21IsAdmin(p) {
		return f21Err(http.StatusForbidden, "forbidden")
	}
	jti := strings.TrimSpace(c.Params("jti"))
	if jti == "" {
		return f21Err(http.StatusBadRequest, "jti_required")
	}
	if err := currentPreviewTicketStore().Revoke(c.Context(), jti, maxPreviewTicketTTL); err != nil {
		return f21Err(http.StatusInternalServerError, "revoke_failed")
	}
	f21Audit(deps, c, p, "*", "preview.ticket.revoke", "ok", jti)
	return c.JSON(fiber.Map{"revoked": true, "jti": jti})
}

// previewTicketOrBearerMiddleware accepts standard Bearer auth OR a valid
// short-lived preview ticket (query param -> HttpOnly cookie + 302 strip).
func previewTicketOrBearerMiddleware(idp auth.IdentityProvider, nowFn func() time.Time) fiber.Handler {
	bearer := auth.RequireBearerHandler(idp)
	return func(c fiber.Ctx) error {
		if strings.HasPrefix(strings.ToLower(strings.TrimSpace(c.Get("Authorization"))), "bearer ") {
			return bearer(c)
		}
		artID := c.Params("art_id")
		if artID == "" {
			rest := strings.TrimPrefix(c.Path(), "/preview/")
			artID, _, _ = strings.Cut(rest, "/")
		}
		queryTok := strings.TrimSpace(c.Query("ticket"))
		cookieTok := strings.TrimSpace(c.Cookies(PreviewTicketCookieName))
		tok := queryTok
		if tok == "" {
			tok = cookieTok
		}
		if tok == "" {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "unauthorized"})
		}
		now := nowFn()
		claims, err := VerifyPreviewTicket(tok, artID, now)
		if err != nil {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": err.Error(), "code": "preview.ticket_invalid"})
		}
		revoked, rerr := currentPreviewTicketStore().IsRevoked(c.Context(), claims.JTI)
		if rerr != nil {
			return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "preview ticket: revocation store unavailable", "code": "preview.ticket_store_unavailable"})
		}
		if revoked {
			return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "preview ticket: revoked", "code": "preview.ticket_revoked"})
		}
		// Strip ?ticket= from URL immediately via 302 after setting scoped HttpOnly cookie.
		if queryTok != "" {
			ok, cerr := currentPreviewTicketStore().Consume(c.Context(), claims.JTI)
			if cerr != nil {
				return c.Status(http.StatusServiceUnavailable).JSON(fiber.Map{"error": "preview ticket: replay store unavailable", "code": "preview.ticket_store_unavailable"})
			}
			if !ok {
				return c.Status(http.StatusUnauthorized).JSON(fiber.Map{"error": "preview ticket: already redeemed", "code": "preview.ticket_replayed"})
			}
			maxAge := int(claims.Exp - now.UTC().Unix())
			if maxAge < 1 {
				maxAge = 1
			}
			c.Cookie(&fiber.Cookie{
				Name:     PreviewTicketCookieName,
				Value:    queryTok,
				Path:     "/preview/" + artID + "/",
				MaxAge:   maxAge,
				HTTPOnly: true,
				SameSite: "Lax",
				Secure:   c.Protocol() == "https",
			})
			c.Set("Referrer-Policy", "no-referrer")
			c.Set("Cache-Control", "private, no-store")
			return c.Redirect().Status(http.StatusFound).To(c.Path())
		}
		c.Locals("auth.principal", auth.Principal{
			ID:         claims.PrincipalID,
			Kind:       auth.KindHuman,
			Workspaces: []string{claims.WorkspaceID},
		})
		return c.Next()
	}
}
