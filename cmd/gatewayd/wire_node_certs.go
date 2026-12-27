package main

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"log"
	"math/big"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/cluster"
	tlspkg "github.com/aegis/aegis/internal/tls"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5/pgxpool"
)

const nodeCertCacheTTL = 15 * time.Second

// NodeCertRevocation represents one admin-revoked node certificate serial.
type NodeCertRevocation struct {
	SerialDec string    `json:"serial_dec"`
	SerialHex string    `json:"serial_hex"`
	NodeID    string    `json:"node_id,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	RevokedBy string    `json:"revoked_by"`
	RevokedAt time.Time `json:"revoked_at"`
}

// NodeCertRevocationStore persists admin-initiated node certificate revocations.
type NodeCertRevocationStore interface {
	List(ctx context.Context) ([]NodeCertRevocation, error)
	Upsert(ctx context.Context, rec NodeCertRevocation) error
	Delete(ctx context.Context, serialDec string) (bool, error)
}

type memoryNodeCertRevocationStore struct {
	mu    sync.RWMutex
	items map[string]NodeCertRevocation
}

func newMemoryNodeCertRevocationStore() *memoryNodeCertRevocationStore {
	return &memoryNodeCertRevocationStore{items: map[string]NodeCertRevocation{}}
}

func (s *memoryNodeCertRevocationStore) List(context.Context) ([]NodeCertRevocation, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]NodeCertRevocation, 0, len(s.items))
	for _, r := range s.items {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].RevokedAt.After(out[j].RevokedAt) })
	return out, nil
}

func (s *memoryNodeCertRevocationStore) Upsert(_ context.Context, rec NodeCertRevocation) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.items[rec.SerialDec] = rec
	return nil
}

func (s *memoryNodeCertRevocationStore) Delete(_ context.Context, serialDec string) (bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.items[serialDec]; !ok {
		return false, nil
	}
	delete(s.items, serialDec)
	return true, nil
}

type pgNodeCertRevocationStore struct {
	pool *pgxpool.Pool
}

func (s *pgNodeCertRevocationStore) List(ctx context.Context) ([]NodeCertRevocation, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT serial_dec, serial_hex, COALESCE(node_id, ''), COALESCE(reason, ''), revoked_by, revoked_at
		  FROM node_cert_revocations
		 ORDER BY revoked_at DESC`)
	if err != nil {
		return nil, fmt.Errorf("node_cert_revocations: list: %w", err)
	}
	defer rows.Close()
	out := make([]NodeCertRevocation, 0)
	for rows.Next() {
		var r NodeCertRevocation
		if err := rows.Scan(&r.SerialDec, &r.SerialHex, &r.NodeID, &r.Reason, &r.RevokedBy, &r.RevokedAt); err != nil {
			return nil, fmt.Errorf("node_cert_revocations: scan: %w", err)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *pgNodeCertRevocationStore) Upsert(ctx context.Context, rec NodeCertRevocation) error {
	_, err := s.pool.Exec(ctx, `
		INSERT INTO node_cert_revocations (serial_dec, serial_hex, node_id, reason, revoked_by, revoked_at)
		VALUES ($1, $2, NULLIF($3, ''), NULLIF($4, ''), $5, $6)
		ON CONFLICT (serial_dec) DO UPDATE
		   SET serial_hex = EXCLUDED.serial_hex,
		       node_id = COALESCE(EXCLUDED.node_id, node_cert_revocations.node_id),
		       reason = COALESCE(EXCLUDED.reason, node_cert_revocations.reason),
		       revoked_by = EXCLUDED.revoked_by,
		       revoked_at = EXCLUDED.revoked_at`,
		rec.SerialDec, rec.SerialHex, rec.NodeID, rec.Reason, rec.RevokedBy, rec.RevokedAt)
	if err != nil {
		return fmt.Errorf("node_cert_revocations: upsert: %w", err)
	}
	return nil
}

func (s *pgNodeCertRevocationStore) Delete(ctx context.Context, serialDec string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `DELETE FROM node_cert_revocations WHERE serial_dec = $1`, serialDec)
	if err != nil {
		return false, fmt.Errorf("node_cert_revocations: delete: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}

// normalizeCertSerial accepts hex (with optional 0x or colons) or decimal and
// returns canonical decimal and uppercase hex representations.
func normalizeCertSerial(raw string) (dec, hexStr string, err error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", "", errors.New("serial is required")
	}
	cleaned := strings.ReplaceAll(strings.ReplaceAll(s, ":", ""), " ", "")
	n := new(big.Int)
	switch {
	case strings.HasPrefix(strings.ToLower(cleaned), "0x"):
		if _, ok := n.SetString(cleaned[2:], 16); !ok {
			return "", "", fmt.Errorf("invalid hex serial %q", raw)
		}
	case strings.Contains(s, ":") || strings.ContainsAny(cleaned, "abcdefABCDEF"):
		if _, ok := n.SetString(cleaned, 16); !ok {
			return "", "", fmt.Errorf("invalid hex serial %q", raw)
		}
	default:
		if _, ok := n.SetString(cleaned, 10); !ok {
			return "", "", fmt.Errorf("invalid serial %q", raw)
		}
	}
	if n.Sign() <= 0 {
		return "", "", fmt.Errorf("serial must be positive: %q", raw)
	}
	return n.String(), strings.ToUpper(n.Text(16)), nil
}

type nodeCertRevocationManager struct {
	crl     *tlspkg.Revocations
	store   NodeCertRevocationStore
	storage string
	reg     *cluster.Registry
	ledger  audit.Ledger

	mu         sync.Mutex
	cached     map[string]bool
	lastLoaded time.Time
}

func newNodeCertRevocationManager(crl *tlspkg.Revocations, pool *pgxpool.Pool, reg *cluster.Registry, ledger audit.Ledger) *nodeCertRevocationManager {
	m := &nodeCertRevocationManager{
		crl:     crl,
		store:   newMemoryNodeCertRevocationStore(),
		storage: "memory",
		reg:     reg,
		ledger:  ledger,
		cached:  map[string]bool{},
	}
	if pool != nil {
		m.store = &pgNodeCertRevocationStore{pool: pool}
		m.storage = "postgres"
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.refreshCache(ctx); err != nil {
			log.Printf("gatewayd: node_cert_revocations initial load failed (will retry): %v", err)
		}
	}
	return m
}

func (m *nodeCertRevocationManager) refreshCache(ctx context.Context) error {
	items, err := m.store.List(ctx)
	if err != nil {
		return err
	}
	next := make(map[string]bool, len(items))
	for _, it := range items {
		next[it.SerialDec] = true
	}
	m.mu.Lock()
	m.cached = next
	m.lastLoaded = time.Now()
	m.mu.Unlock()
	return nil
}

func (m *nodeCertRevocationManager) IsRevoked(cert *x509.Certificate) bool {
	if m == nil || cert == nil {
		return false
	}
	if m.crl != nil && m.crl.Revoked(cert) {
		return true
	}
	m.mu.Lock()
	stale := time.Since(m.lastLoaded) >= nodeCertCacheTTL
	m.mu.Unlock()
	if stale {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		err := m.refreshCache(ctx)
		cancel()
		if err != nil {
			// Back off for nodeCertCacheTTL on transient PG errors so incoming
			// WS frames do not each block synchronously for 2s.
			m.mu.Lock()
			m.lastLoaded = time.Now()
			m.mu.Unlock()
			log.Printf("gatewayd: node cert revocation cache refresh failed (backing off %s): %v", nodeCertCacheTTL, err)
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if cert.SerialNumber == nil {
		return false
	}
	return m.cached[cert.SerialNumber.String()]
}

func (m *nodeCertRevocationManager) registerRoutes(app *fiber.App, idp auth.IdentityProvider) {
	m.registerRoutesOnRouter(app.Group("/api/v1", auth.RequireBearerHandler(idp)))
}

func (m *nodeCertRevocationManager) registerRoutesOnRouter(api fiber.Router) {
	g := api.Group("/nodes/revocations", authz.RequireAdminFlag)

	g.Get("/", func(c fiber.Ctx) error {
		items, err := m.store.List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "revocation_store_unavailable", "detail": err.Error()})
		}
		return c.JSON(fiber.Map{
			"crl":     m.crl.Info(),
			"items":   items,
			"storage": m.storage,
		})
	})

	g.Post("/", func(c fiber.Ctx) error {
		var body struct {
			Serial string `json:"serial"`
			NodeID string `json:"node_id"`
			Reason string `json:"reason"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "invalid json"})
		}
		dec, hexStr, err := normalizeCertSerial(body.Serial)
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		actor := "admin"
		if p, ok := auth.PrincipalFrom(c); ok && p.ID != "" {
			actor = p.ID
		}
		nodeID := strings.TrimSpace(body.NodeID)
		rec := NodeCertRevocation{
			SerialDec: dec,
			SerialHex: hexStr,
			NodeID:    nodeID,
			Reason:    strings.TrimSpace(body.Reason),
			RevokedBy: actor,
			RevokedAt: time.Now().UTC(),
		}
		if err := m.store.Upsert(c.Context(), rec); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "revoke_failed", "detail": err.Error()})
		}
		_ = m.refreshCache(c.Context())
		if nodeID != "" && m.reg != nil {
			if _, ok := m.reg.Get(nodeID); ok {
				m.reg.SetOffline(nodeID, time.Now().UTC())
			}
		}
		appendNodeAudit(c.Context(), m.ledger, c, "node.cert_revoke", strings.TrimSpace(nodeID+":"+hexStr))
		return c.Status(fiber.StatusCreated).JSON(rec)
	})

	g.Post("/reload", func(c fiber.Ctx) error {
		if m.crl == nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": "crl_not_configured"})
		}
		if err := m.crl.Reload(); err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "crl_reload_failed", "detail": err.Error()})
		}
		_ = m.refreshCache(c.Context())
		appendNodeAudit(c.Context(), m.ledger, c, "node.cert_crl_reload", m.crl.Info().Path)
		items, err := m.store.List(c.Context())
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "revocation_store_unavailable", "detail": err.Error()})
		}
		return c.JSON(fiber.Map{
			"crl":     m.crl.Info(),
			"items":   items,
			"storage": m.storage,
		})
	})

	g.Delete("/:serial", func(c fiber.Ctx) error {
		dec, hexStr, err := normalizeCertSerial(c.Params("serial"))
		if err != nil {
			return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": err.Error()})
		}
		deleted, err := m.store.Delete(c.Context(), dec)
		if err != nil {
			return c.Status(fiber.StatusInternalServerError).JSON(fiber.Map{"error": "unrevoke_failed", "detail": err.Error()})
		}
		if !deleted {
			return c.Status(fiber.StatusNotFound).JSON(fiber.Map{"error": "revocation_not_found"})
		}
		_ = m.refreshCache(c.Context())
		appendNodeAudit(c.Context(), m.ledger, c, "node.cert_unrevoke", hexStr)
		return c.JSON(fiber.Map{"deleted": true, "serial_dec": dec, "serial_hex": hexStr})
	})
}
