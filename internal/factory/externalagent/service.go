package externalagent

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// Service implements DF-11..DF-13 invariants in-memory (and backs tests / opt-in runtime).
type Service struct {
	mu                  sync.Mutex
	Flags               RuntimeFlags
	Client              *http.Client
	AllowPrivateForTest bool // test-only override for loopback httptest servers
	heads               map[string]Head
	revisions           map[string][]Revision
	invocations         map[string]Invocation
	tombstones          map[string]bool // entity_kind + "\x00" + entity_id
	seq                 int
}

func NewService(flags RuntimeFlags) *Service {
	return &Service{
		Flags:       flags,
		Client:      redact.NewSSRFSafeHTTPClient(5 * time.Second),
		heads:       map[string]Head{},
		revisions:   map[string][]Revision{},
		invocations: map[string]Invocation{},
		tombstones:  map[string]bool{},
	}
}

func validAuthKind(k string) bool {
	return k == "none" || k == "bearer"
}

func (s *Service) nextID(prefix string) string {
	s.seq++
	return fmt.Sprintf("%s_%d", prefix, s.seq)
}

// Create registers a new external agent head and its initial revision.
func (s *Service) Create(wsID, displayName, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	if !s.Flags.AllowNewAdmission() {
		return Head{}, Revision{}, ErrDisabled
	}
	if strings.TrimSpace(wsID) == "" || strings.TrimSpace(displayName) == "" || strings.TrimSpace(endpointURL) == "" {
		return Head{}, Revision{}, fmt.Errorf("workspace_id, display_name, and endpoint_url required")
	}
	if !validAuthKind(authKind) {
		return Head{}, Revision{}, fmt.Errorf("invalid auth_kind %q (expected none or bearer)", authKind)
	}
	if authKind == "bearer" && strings.TrimSpace(secretRef) == "" {
		return Head{}, Revision{}, fmt.Errorf("secret_ref required for bearer auth")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	h := Head{
		ID:               s.nextID("xagt"),
		WorkspaceID:      wsID,
		DisplayName:      displayName,
		ActiveRevisionNo: 1,
		Enabled:          true,
		BindingEpoch:     1,
		CreatedAt:        now,
		UpdatedAt:        now,
	}
	rev := Revision{
		ID:          s.nextID("xrev"),
		AgentID:     h.ID,
		RevisionNo:  1,
		EndpointURL: endpointURL,
		AuthKind:    authKind,
		SecretRef:   secretRef,
		HasCred:     secretRef != "",
		SavedBy:     actor,
		SavedAt:     now,
	}
	h.ActiveRevisionID = rev.ID
	s.heads[h.ID] = h
	s.revisions[h.ID] = []Revision{rev}
	return h, rev, nil
}

// Get returns the current head for agentID (or ErrNotFound / ErrTombstoned).
func (s *Service) Get(agentID string) (Head, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstones["external_agent\x00"+agentID] {
		return Head{}, ErrTombstoned
	}
	h, ok := s.heads[agentID]
	if !ok {
		return Head{}, ErrNotFound
	}
	return h, nil
}

// SaveConnection creates a new immutable revision using optimistic concurrency
// (expectedRevisionNo). Stale callers receive ErrRevisionConflict (HTTP 409)
// and must choose "use latest" or "keep edits" explicitly (DF-11).
// Also enforces DF-14 destination-change credential invalidation.
func (s *Service) SaveConnection(agentID string, expectedRevisionNo int, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstones["external_agent\x00"+agentID] {
		return Head{}, Revision{}, ErrTombstoned
	}
	h, ok := s.heads[agentID]
	if !ok {
		return Head{}, Revision{}, ErrNotFound
	}
	if h.ActiveRevisionNo != expectedRevisionNo {
		return Head{}, Revision{}, ErrRevisionConflict
	}
	if !validAuthKind(authKind) {
		return Head{}, Revision{}, fmt.Errorf("invalid auth_kind %q (expected none or bearer)", authKind)
	}
	revs := s.revisions[agentID]
	prev := revs[len(revs)-1]
	// DF-14: changing endpoint URL requires supplying fresh credential material
	// (checked before generic bearer validation so callers get the specific error).
	if err := redact.RequireCredentialOnDestinationChange(
		map[string]string{"url": prev.EndpointURL},
		map[string]string{"url": endpointURL},
		strings.TrimSpace(secretRef) != "",
	); err != nil {
		return Head{}, Revision{}, err
	}
	if authKind == "bearer" && strings.TrimSpace(secretRef) == "" {
		return Head{}, Revision{}, fmt.Errorf("secret_ref required for bearer auth")
	}
	now := time.Now().UTC()
	nextNo := h.ActiveRevisionNo + 1
	rev := Revision{
		ID:          s.nextID("xrev"),
		AgentID:     agentID,
		RevisionNo:  nextNo,
		EndpointURL: endpointURL,
		AuthKind:    authKind,
		SecretRef:   secretRef,
		HasCred:     secretRef != "",
		SavedBy:     actor,
		SavedAt:     now,
	}
	h.ActiveRevisionID = rev.ID
	h.ActiveRevisionNo = nextNo
	h.UpdatedAt = now
	s.heads[agentID] = h
	s.revisions[agentID] = append(revs, rev)
	return h, rev, nil
}

// VerifyAgentCard reads only the public A2A Agent Card (GET /.well-known/agent.json)
// and NEVER sends a business request (DF-11). Enforces SSRF protection and
// DF-17 *url.Error redaction.
func (s *Service) VerifyAgentCard(ctx context.Context, endpointURL string) (map[string]any, error) {
	if !s.AllowPrivateForTest {
		if err := redact.ValidatePublicHTTPURL(ctx, endpointURL); err != nil {
			return nil, err
		}
	}
	cardURL := strings.TrimRight(strings.TrimSpace(endpointURL), "/") + "/.well-known/agent.json"
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cardURL, nil)
	if err != nil {
		return nil, redact.SanitizeHTTPError(redact.WithSensitiveHTTPLog(ctx), err)
	}
	client := s.Client
	if client == nil {
		client = redact.NewSSRFSafeHTTPClient(5 * time.Second)
	}
	resp, err := redact.DoSensitiveHTTP(client, req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("agent card HTTP %d", resp.StatusCode)
	}
	raw, err := redact.ReadBounded(resp.Body, 256<<10)
	if err != nil {
		return nil, err
	}
	var card map[string]any
	if err := json.Unmarshal(raw, &card); err != nil {
		return nil, err
	}
	return card, nil
}

// Rebind increments binding_epoch on every target change, including A -> B -> A (DF-12).
func (s *Service) Rebind(agentID string) (Head, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstones["external_agent\x00"+agentID] {
		return Head{}, ErrTombstoned
	}
	h, ok := s.heads[agentID]
	if !ok {
		return Head{}, ErrNotFound
	}
	h.BindingEpoch++
	h.UpdatedAt = time.Now().UTC()
	s.heads[agentID] = h
	return h, nil
}

// Delete records a permanent tombstone so late callbacks can never revive it (DF-12).
func (s *Service) Delete(agentID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.heads[agentID]; !ok {
		return ErrNotFound
	}
	delete(s.heads, agentID)
	s.tombstones["external_agent\x00"+agentID] = true
	return nil
}

// HandleLateCallback refuses callbacks targeting tombstoned agents (DF-12).
func (s *Service) HandleLateCallback(agentID, invID, remoteState string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.tombstones["external_agent\x00"+agentID] {
		return ErrTombstoned
	}
	inv, ok := s.invocations[invID]
	if !ok {
		return ErrNotFound
	}
	inv.RemoteTaskState = remoteState
	inv.UpdatedAt = time.Now().UTC()
	s.invocations[invID] = inv
	return nil
}

// CanRetrySend prevents automatic retry of an unknown submission lacking a RemoteTaskID (DF-12).
func CanRetrySend(inv Invocation) error {
	if inv.LocalWaitState == WaitUnknown && inv.RemoteTaskID == "" {
		return ErrUnknownNoRetry
	}
	return nil
}
