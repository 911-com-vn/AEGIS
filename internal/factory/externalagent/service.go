package externalagent

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/redact"
)

// Service implements DF-11..DF-13 invariants. When Store is non-nil (e.g.
// NewPostgresStore(pool) for migration 0077), all mutations and lookups persist
// durably in PostgreSQL; otherwise it uses in-memory maps (unit tests).
type Service struct {
	mu                  sync.Mutex
	Flags               RuntimeFlags
	Store               Store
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

// NewServiceWithStore constructs a durable Service backed by Postgres 0077.
func NewServiceWithStore(flags RuntimeFlags, store Store) *Service {
	svc := NewService(flags)
	svc.Store = store
	return svc
}

func validAuthKind(k string) bool {
	return k == "none" || k == "bearer"
}

// validSecretRef enforces secret-reference prefixes (vault:, env:, kms:) so
// raw plaintext bearer tokens can never be persisted in the database.
func validSecretRef(ref string) bool {
	r := strings.TrimSpace(ref)
	if r == "" {
		return true
	}
	for _, prefix := range []string{"vault:", "env:", "kms:"} {
		if strings.HasPrefix(r, prefix) && len(r) > len(prefix) {
			return true
		}
	}
	return false
}

func newRandomID(prefix string) string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("%s_%d_%s", prefix, time.Now().UTC().UnixNano(), hex.EncodeToString(b[:]))
}

func (s *Service) nextID(prefix string) string {
	if s.Store != nil {
		return newRandomID(prefix)
	}
	s.seq++
	return fmt.Sprintf("%s_%d", prefix, s.seq)
}

// Create registers a new external agent head and its initial revision.
func (s *Service) Create(wsID, displayName, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	return s.CreateCtx(context.Background(), wsID, displayName, endpointURL, authKind, secretRef, actor)
}

func (s *Service) CreateCtx(ctx context.Context, wsID, displayName, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	if !s.Flags.AllowNewAdmission() {
		return Head{}, Revision{}, ErrDisabled
	}
	if strings.TrimSpace(wsID) == "" || strings.TrimSpace(displayName) == "" || strings.TrimSpace(endpointURL) == "" {
		return Head{}, Revision{}, fmt.Errorf("workspace_id, display_name, and endpoint_url required")
	}
	if !s.AllowPrivateForTest {
		if err := redact.ValidatePublicHTTPURLSyntax(endpointURL); err != nil {
			return Head{}, Revision{}, err
		}
	}
	if !validAuthKind(authKind) {
		return Head{}, Revision{}, fmt.Errorf("invalid auth_kind %q (expected none or bearer)", authKind)
	}
	if authKind == "bearer" && strings.TrimSpace(secretRef) == "" {
		return Head{}, Revision{}, fmt.Errorf("secret_ref required for bearer auth")
	}
	if !validSecretRef(secretRef) {
		return Head{}, Revision{}, fmt.Errorf("invalid secret_ref: must start with vault:, env:, or kms:")
	}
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
	if s.Store != nil {
		if err := s.Store.Create(ctx, h, rev); err != nil {
			return Head{}, Revision{}, err
		}
		return h, rev, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.heads[h.ID] = h
	s.revisions[h.ID] = []Revision{rev}
	return h, rev, nil
}

// Get returns the current head for agentID (or ErrNotFound / ErrTombstoned).
func (s *Service) Get(agentID string) (Head, error) {
	return s.GetCtx(context.Background(), agentID)
}

func (s *Service) GetCtx(ctx context.Context, agentID string) (Head, error) {
	if s.Store != nil {
		return s.Store.GetHead(ctx, agentID)
	}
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

// ListCtx lists active (non-tombstoned) heads scoped to the caller's workspaces.
func (s *Service) ListCtx(ctx context.Context, workspaces []string) ([]Head, error) {
	if s.Store != nil {
		return s.Store.ListHeads(ctx, workspaces)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	allowed := map[string]bool{}
	for _, w := range workspaces {
		allowed[w] = true
	}
	out := make([]Head, 0)
	for _, h := range s.heads {
		if allowed[h.WorkspaceID] && !s.tombstones["external_agent\x00"+h.ID] {
			out = append(out, h)
		}
	}
	return out, nil
}

// GetActiveRevisionCtx returns the active immutable revision (SecretRef stripped in JSON).
func (s *Service) GetActiveRevisionCtx(ctx context.Context, agentID string) (Revision, error) {
	if s.Store != nil {
		return s.Store.GetActiveRevision(ctx, agentID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	revs := s.revisions[agentID]
	if len(revs) == 0 {
		return Revision{}, ErrNotFound
	}
	return revs[len(revs)-1], nil
}

// SaveConnection creates a new immutable revision using optimistic concurrency
// (expectedRevisionNo). Stale callers receive ErrRevisionConflict (HTTP 409)
// and also enforces DF-14 destination-change credential invalidation.
func (s *Service) SaveConnection(agentID string, expectedRevisionNo int, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	return s.SaveConnectionCtx(context.Background(), agentID, expectedRevisionNo, endpointURL, authKind, secretRef, actor)
}

func (s *Service) SaveConnectionCtx(ctx context.Context, agentID string, expectedRevisionNo int, endpointURL, authKind, secretRef, actor string) (Head, Revision, error) {
	if !validAuthKind(authKind) {
		return Head{}, Revision{}, fmt.Errorf("invalid auth_kind %q (expected none or bearer)", authKind)
	}
	if !s.AllowPrivateForTest {
		if err := redact.ValidatePublicHTTPURLSyntax(endpointURL); err != nil {
			return Head{}, Revision{}, err
		}
	}
	if !validSecretRef(secretRef) {
		return Head{}, Revision{}, fmt.Errorf("invalid secret_ref: must start with vault:, env:, or kms:")
	}
	if s.Store != nil {
		cur, err := s.Store.GetHead(ctx, agentID)
		if err != nil {
			return Head{}, Revision{}, err
		}
		if cur.ActiveRevisionNo != expectedRevisionNo {
			return Head{}, Revision{}, ErrRevisionConflict
		}
		prev, err := s.Store.GetActiveRevision(ctx, agentID)
		if err != nil {
			return Head{}, Revision{}, err
		}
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
		rev := Revision{
			ID:          s.nextID("xrev"),
			AgentID:     agentID,
			EndpointURL: endpointURL,
			AuthKind:    authKind,
			SecretRef:   secretRef,
			HasCred:     secretRef != "",
			SavedBy:     actor,
			SavedAt:     now,
		}
		return s.Store.SaveRevision(ctx, agentID, expectedRevisionNo, rev)
	}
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
	return s.RebindCtx(context.Background(), agentID)
}

func (s *Service) RebindCtx(ctx context.Context, agentID string) (Head, error) {
	if s.Store != nil {
		return s.Store.Rebind(ctx, agentID)
	}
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
	return s.DeleteCtx(context.Background(), agentID, "system")
}

func (s *Service) DeleteCtx(ctx context.Context, agentID, actor string) error {
	if s.Store != nil {
		return s.Store.DeleteWithTombstone(ctx, agentID, actor)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, ok := s.heads[agentID]; !ok {
		return ErrNotFound
	}
	delete(s.heads, agentID)
	s.tombstones["external_agent\x00"+agentID] = true
	return nil
}

// CreateInvocationCtx persists one idempotent business dispatch attempt (DF-12/DF-13).
func (s *Service) CreateInvocationCtx(ctx context.Context, agentID, idempotencyKey, remoteTaskID string, localWait LocalWaitState, inTok, outTok *int) (Invocation, error) {
	if !s.Flags.AllowNewAdmission() {
		return Invocation{}, ErrDisabled
	}
	h, err := s.GetCtx(ctx, agentID)
	if err != nil {
		return Invocation{}, err
	}
	if localWait == "" {
		localWait = WaitPending
	}
	now := time.Now().UTC()
	inv := Invocation{
		ID:              s.nextID("xinv"),
		WorkspaceID:     h.WorkspaceID,
		AgentID:         h.ID,
		RevisionID:      h.ActiveRevisionID,
		BindingEpoch:    h.BindingEpoch,
		RemoteTaskID:    remoteTaskID,
		LocalWaitState:  localWait,
		RemoteTaskState: "unknown",
		CancelOutcome:   "none",
		ExporterAck:     "none",
		InputTokens:     inTok,
		OutputTokens:    outTok,
		IdempotencyKey:  idempotencyKey,
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	if s.Store != nil {
		return s.Store.CreateInvocation(ctx, inv)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invocations[inv.ID] = inv
	return inv, nil
}

// ListInvocationsCtx returns all invocations and honest RollupTokens (0 vs nil, DF-13).
func (s *Service) ListInvocationsCtx(ctx context.Context, agentID string) ([]Invocation, *int, error) {
	var list []Invocation
	var err error
	if s.Store != nil {
		list, err = s.Store.ListInvocations(ctx, agentID)
	} else {
		s.mu.Lock()
		for _, inv := range s.invocations {
			if inv.AgentID == agentID {
				list = append(list, inv)
			}
		}
		s.mu.Unlock()
	}
	if err != nil {
		return nil, nil, err
	}
	return list, RollupTokens(list), nil
}

// GetInvocationCtx loads one invocation by (agentID, invID).
func (s *Service) GetInvocationCtx(ctx context.Context, agentID, invID string) (Invocation, error) {
	if s.Store != nil {
		return s.Store.GetInvocation(ctx, agentID, invID)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	inv, ok := s.invocations[invID]
	if !ok || inv.AgentID != agentID {
		return Invocation{}, ErrNotFound
	}
	return inv, nil
}

// HandleLateCallback refuses callbacks targeting tombstoned agents (DF-12).
func (s *Service) HandleLateCallback(agentID, invID, remoteState string) error {
	return s.HandleLateCallbackCtx(context.Background(), agentID, invID, remoteState)
}

func (s *Service) HandleLateCallbackCtx(ctx context.Context, agentID, invID, remoteState string) error {
	if !s.Flags.AllowReconcile() {
		return ErrDisabled
	}
	if s.Store != nil {
		return s.Store.UpdateRemoteState(ctx, agentID, invID, remoteState)
	}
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

// ListPendingReconcileCtx lists invocations still eligible for drain reconciliation (DF-13).
func (s *Service) ListPendingReconcileCtx(ctx context.Context, limit int) ([]Invocation, error) {
	if !s.Flags.AllowReconcile() {
		return []Invocation{}, nil
	}
	if s.Store != nil {
		return s.Store.ListPendingReconcile(ctx, limit)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Invocation, 0)
	for _, inv := range s.invocations {
		if inv.LocalWaitState == WaitPending || inv.LocalWaitState == WaitWaiting || inv.LocalWaitState == WaitUnknown {
			out = append(out, inv)
		}
	}
	return out, nil
}

// CanRetrySend prevents automatic retry of an unknown submission lacking a RemoteTaskID (DF-12).
func CanRetrySend(inv Invocation) error {
	if inv.LocalWaitState == WaitUnknown && inv.RemoteTaskID == "" {
		return ErrUnknownNoRetry
	}
	return nil
}
