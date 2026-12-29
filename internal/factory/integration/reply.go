package integration

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/aegis/aegis/internal/factory/workitem"
)

// Reply kinds from §7.2.
const (
	ReplyAck      = "ack"
	ReplyProgress = "progress"
	ReplyQuestion = "question"
	ReplyResult   = "result"
	ReplyError    = "error"
)

// Reply states from migration 0020.
const (
	ReplyPending = "pending"
	ReplySent    = "sent"
	ReplyFailed  = "failed"
	ReplySkipped = "skipped"
)

// HTTPStatusError carries an upstream 4xx/5xx status for retry classification.
type HTTPStatusError struct {
	Status int
	Body   string
}

func (e *HTTPStatusError) Error() string { return fmt.Sprintf("upstream http %d: %s", e.Status, e.Body) }

// ReplyRow is one row of integration_replies (§4, §7.2).
type ReplyRow struct {
	ID             string          `json:"id"`
	WorkItemID     string          `json:"work_item_id"`
	WorkspaceID    string          `json:"workspace_id,omitempty"`
	Source         string          `json:"source"`
	Kind           string          `json:"kind"`
	DedupeKey      string          `json:"dedupe_key"`
	TargetRef      json.RawMessage `json:"target_ref"`
	Body           string          `json:"body"`
	State          string          `json:"state"`
	Attempts       int             `json:"attempts"`
	ExternalRef    string          `json:"external_ref,omitempty"`
	LastError      string          `json:"last_error,omitempty"`
	CreatedAt      time.Time       `json:"created_at"`
	SentAt         *time.Time      `json:"sent_at,omitempty"`
	EventSeq       int64           `json:"-"`
	AuthorityChain string          `json:"-"`
}

// ReplyStore persists the outbox with dedupe_key uniqueness.
type ReplyStore interface {
	Enqueue(ctx context.Context, r ReplyRow) (ReplyRow, bool, error)
	Get(ctx context.Context, dedupeKey string) (ReplyRow, error)
	ListPending(ctx context.Context, limit int) ([]ReplyRow, error)
	Update(ctx context.Context, id string, state, externalRef, lastError string, attempts int) error
}

// DedupeKey is the at-least-once outbox key (§7.2).
func DedupeKey(workItemID string, eventSeq int64, kind string) string {
	return fmt.Sprintf("wi:%s:%d:%s", workItemID, eventSeq, kind)
}

// MapEventType maps a F16 work_item_events type to a reply kind.
func MapEventType(evType string) (string, bool) {
	switch evType {
	case "work_item.created":
		return ReplyAck, true
	case "stage.completed":
		return ReplyProgress, true
	case "gate.opened":
		return ReplyQuestion, true
	case "work_item.completed":
		return ReplyResult, true
	case "work_item.failed":
		return ReplyError, true
	case "work_item.cancelled":
		return ReplyResult, true
	default:
		return "", false
	}
}

// TargetFromSourceRef parses the canonical source_ref object (§6.4).
func TargetFromSourceRef(source string, ref map[string]any) (ReplyTarget, bool) {
	switch source {
	case "github":
		repo := jsonString(ref, "repo")
		number := jsonInt(ref, "number")
		if repo == "" || number <= 0 {
			return ReplyTarget{}, false
		}
		kind := jsonString(ref, "kind")
		if kind != "pr" {
			kind = "issue"
		}
		return ReplyTarget{Source: "github", Kind: kind, Repo: repo, Number: number}, true
	case "linear":
		id := jsonString(ref, "issue_id")
		if id == "" {
			return ReplyTarget{}, false
		}
		return ReplyTarget{Source: "linear", Kind: "issue", IssueID: id, TeamID: jsonString(ref, "team_id")}, true
	case "slack":
		ch := jsonString(ref, "channel")
		if ch == "" {
			return ReplyTarget{}, false
		}
		return ReplyTarget{Source: "slack", Kind: "thread", Channel: ch, ThreadTS: jsonString(ref, "thread_ts"), TeamID: jsonString(ref, "team_id")}, true
	default:
		return ReplyTarget{}, false
	}
}

// MemoryReplyStore is the deterministic in-memory outbox.
type MemoryReplyStore struct {
	mu    sync.Mutex
	byKey map[string]ReplyRow
	order []string
	now   func() time.Time
}

func NewMemoryReplyStore() *MemoryReplyStore {
	return &MemoryReplyStore{byKey: map[string]ReplyRow{}, now: time.Now}
}

func (s *MemoryReplyStore) Enqueue(_ context.Context, r ReplyRow) (ReplyRow, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if r.DedupeKey == "" {
		r.DedupeKey = DedupeKey(r.WorkItemID, r.EventSeq, r.Kind)
	}
	if old, ok := s.byKey[r.DedupeKey]; ok {
		return old, false, nil
	}
	if r.ID == "" {
		r.ID = fmt.Sprintf("rpl_%d", len(s.order)+1)
	}
	if r.State == "" {
		r.State = ReplyPending
	}
	if r.CreatedAt.IsZero() {
		r.CreatedAt = time.Now().UTC()
		if s.now != nil {
			r.CreatedAt = s.now().UTC()
		}
	}
	s.byKey[r.DedupeKey] = r
	s.order = append(s.order, r.DedupeKey)
	return r, true, nil
}

func (s *MemoryReplyStore) Get(_ context.Context, dedupeKey string) (ReplyRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byKey[dedupeKey]
	if !ok {
		return ReplyRow{}, errors.New("reply_not_found")
	}
	return r, nil
}

func (s *MemoryReplyStore) ListPending(_ context.Context, limit int) ([]ReplyRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ReplyRow{}
	for _, k := range s.order {
		r := s.byKey[k]
		if r.State == ReplyPending {
			out = append(out, r)
			if limit > 0 && len(out) >= limit {
				break
			}
		}
	}
	return out, nil
}

func (s *MemoryReplyStore) Update(_ context.Context, id string, state, externalRef, lastError string, attempts int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, k := range s.order {
		r := s.byKey[k]
		if r.ID != id {
			continue
		}
		r.State, r.ExternalRef, r.LastError, r.Attempts = state, externalRef, lastError, attempts
		if state == ReplySent && r.SentAt == nil {
			t := time.Now().UTC()
			r.SentAt = &t
		}
		s.byKey[k] = r
		return nil
	}
	return errors.New("reply_not_found")
}

// Snapshot returns all rows in insertion order (test helper).
func (s *MemoryReplyStore) Snapshot() []ReplyRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ReplyRow, 0, len(s.order))
	for _, k := range s.order {
		out = append(out, s.byKey[k])
	}
	return out
}

// ---- PostgreSQL outbox (0020) -------------------------------------------

type PostgresReplyStore struct {
	db AdmissionDB
}

func NewPostgresReplyStore(db AdmissionDB) *PostgresReplyStore {
	return &PostgresReplyStore{db: db}
}

func (s *PostgresReplyStore) Enqueue(ctx context.Context, r ReplyRow) (ReplyRow, bool, error) {
	if r.DedupeKey == "" {
		r.DedupeKey = DedupeKey(r.WorkItemID, r.EventSeq, r.Kind)
	}
	if r.State == "" {
		r.State = ReplyPending
	}
	if r.ID == "" {
		r.ID = newReplyID()
	}
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return ReplyRow{}, false, err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	tag, err := tx.Exec(ctx, `INSERT INTO integration_replies
		(id, work_item_id, source, kind, dedupe_key, target_ref, body, state)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT (dedupe_key) DO NOTHING`,
		r.ID, r.WorkItemID, r.Source, r.Kind, r.DedupeKey, []byte(r.TargetRef), r.Body, r.State)
	if err != nil {
		return ReplyRow{}, false, err
	}
	if tag.RowsAffected() == 0 {
		row, gerr := s.Get(ctx, r.DedupeKey)
		return row, false, gerr
	}
	if err := tx.Commit(ctx); err != nil {
		return ReplyRow{}, false, err
	}
	row, err := s.Get(ctx, r.DedupeKey)
	return row, err == nil, err
}

func (s *PostgresReplyStore) Get(ctx context.Context, dedupeKey string) (ReplyRow, error) {
	var db DBTX
	if c, ok := s.db.(DBTX); ok {
		db = c
	} else {
		return ReplyRow{}, errors.New("reply store does not expose query")
	}
	var r ReplyRow
	var target []byte
	err := db.QueryRow(ctx, `SELECT id, work_item_id, source, kind, dedupe_key, target_ref, body,
		state, attempts, COALESCE(external_ref,''), COALESCE(last_error,''), created_at, sent_at
		FROM integration_replies WHERE dedupe_key=$1`, dedupeKey).
		Scan(&r.ID, &r.WorkItemID, &r.Source, &r.Kind, &r.DedupeKey, &target, &r.Body,
			&r.State, &r.Attempts, &r.ExternalRef, &r.LastError, &r.CreatedAt, &r.SentAt)
	r.TargetRef = json.RawMessage(target)
	return r, err
}

func (s *PostgresReplyStore) ListPending(ctx context.Context, limit int) ([]ReplyRow, error) {
	c, ok := s.db.(DBTX)
	if !ok {
		return nil, errors.New("reply store does not expose query")
	}
	rows, err := c.Query(ctx, `SELECT id, work_item_id, source, kind, dedupe_key, target_ref, body,
		state, attempts, COALESCE(external_ref,''), COALESCE(last_error,''), created_at, sent_at
		FROM integration_replies r WHERE state='pending'
		  AND created_at + (attempts * attempts) * INTERVAL '15 seconds' <= NOW()
		  -- not while an earlier reply of the work item is waiting to be retried
		  AND NOT EXISTS (SELECT 1 FROM integration_replies e
		    WHERE e.work_item_id = r.work_item_id AND e.state = 'pending' AND e.id < r.id
		      AND e.created_at + (e.attempts * e.attempts) * INTERVAL '15 seconds' > NOW())
		ORDER BY id LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReplyRow{}
	for rows.Next() {
		var r ReplyRow
		var target []byte
		if err := rows.Scan(&r.ID, &r.WorkItemID, &r.Source, &r.Kind, &r.DedupeKey, &target, &r.Body,
			&r.State, &r.Attempts, &r.ExternalRef, &r.LastError, &r.CreatedAt, &r.SentAt); err != nil {
			return nil, err
		}
		r.TargetRef = json.RawMessage(target)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *PostgresReplyStore) Update(ctx context.Context, id, state, externalRef, lastError string, attempts int) error {
	_, err := s.db.(DBTX).Exec(ctx, `UPDATE integration_replies
		SET state=$2, external_ref=$3, last_error=$4, attempts=$5,
		    sent_at = CASE WHEN $2='sent' THEN COALESCE(sent_at, NOW()) ELSE sent_at END
		WHERE id=$1`, id, state, externalRef, lastError, attempts)
	return err
}

// maxReplyAttempts bounds retries of a transient send error. With the
// quadratic delay in PostgresReplyStore.ListPending this spans over an hour.
const maxReplyAttempts = 10

// newReplyID returns a time-ordered row id, so sorting by id keeps send order.
func newReplyID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return fmt.Sprintf("rpl_%016x%x", time.Now().UnixNano(), b)
}

// ReplyMarker is hidden in GitHub and Linear replies so that the webhook they
// cause is recognised as our own and never starts another work item.
const ReplyMarker = "<!-- aegis:reply -->"

// ---- dispatcher (D19.6, D19.9) -------------------------------------------

// ReplyFanout enqueues and dispatches replies. Failure never blocks work item
// state transitions; pending rows are retried by the worker.
type ReplyFanout struct {
	Store        ReplyStore
	Registry     *Registry
	Admission    *Admission
	Now          func() time.Time
	Redactor     func(string) (string, error)
	KnownSecrets []string
	RepoAllowed  func(ctx context.Context, workspaceID, source, targetScope string) bool
}

func (f *ReplyFanout) redactBody(body string) (string, error) {
	var custom func(string) (string, error)
	var secrets []string
	if f != nil {
		custom = f.Redactor
		secrets = f.KnownSecrets
	}
	clean, _, err := scrubWithRedactor(body, custom, secrets...)
	return clean, err
}

func (f *ReplyFanout) Enqueue(ctx context.Context, r ReplyRow) (ReplyRow, bool, error) {
	if f == nil || f.Store == nil {
		return ReplyRow{}, false, nil
	}
	if r.DedupeKey == "" {
		r.DedupeKey = DedupeKey(r.WorkItemID, r.EventSeq, r.Kind)
	}
	if len(r.TargetRef) == 0 {
		r.TargetRef = json.RawMessage("{}")
	}
	// D19.9 / F19-F3: every outbound body is scrubbed BEFORE being persisted;
	// fail closed if redaction errors so raw secrets never hit integration_replies.
	clean, rerr := f.redactBody(r.Body)
	if rerr != nil {
		r.Body = "[redaction_failed]"
		r.State = ReplyFailed
		r.LastError = ErrDLPRedactionFailed.Error()
		stored, _, _ := f.Store.Enqueue(ctx, r)
		return stored, false, rerr
	}
	r.Body = clean
	return f.Store.Enqueue(ctx, r)
}

// Dispatch sends one outbox row through the source adapter with attribution
// headers. Any error is recorded on the row and swallowed (D19.6), except DLP
// redaction errors which fail closed before calling the adapter (F19-F3).
func (f *ReplyFanout) Dispatch(ctx context.Context, row ReplyRow) error {
	if f == nil || f.Store == nil || f.Registry == nil {
		return nil
	}
	adapter, err := f.Registry.Get(row.Source)
	if err != nil {
		_ = f.Store.Update(ctx, row.ID, ReplySkipped, "", err.Error(), row.Attempts)
		return nil
	}
	rel, err := f.Admission.Acquire(ctx, "reply:"+row.WorkItemID)
	if err != nil {
		return err // caller can re-enqueue with backoff
	}
	defer rel()
	var target ReplyTarget
	if err := json.Unmarshal(row.TargetRef, &target); err != nil || target.Source == "" {
		_ = f.Store.Update(ctx, row.ID, ReplySkipped, "", "invalid_target_ref", row.Attempts)
		return nil
	}
	if target.Source != row.Source {
		_ = f.Store.Update(ctx, row.ID, ReplySkipped, "", "target_source_mismatch", row.Attempts)
		return nil
	}
	if target.WorkspaceID == "" && row.WorkspaceID != "" {
		target.WorkspaceID = row.WorkspaceID
	}
	if f.RepoAllowed != nil && !f.RepoAllowed(ctx, target.WorkspaceID, target.Source, replyTargetScope(target)) {
		_ = f.Store.Update(ctx, row.ID, ReplyFailed, "", "reply_target_not_allowed", row.Attempts)
		return nil
	}
	body, rerr := f.redactBody(row.Body)
	if rerr != nil {
		_ = f.Store.Update(ctx, row.ID, ReplyFailed, "", ErrDLPRedactionFailed.Error(), row.Attempts+1)
		return rerr
	}
	headers := map[string]string{
		HeaderWorkItem:           row.WorkItemID,
		HeaderAuthorityChainHash: AuthorityChainHash(row.AuthorityChain),
	}
	attempts := row.Attempts + 1
	if row.Source == "github" || row.Source == "linear" {
		body += "\n\n" + ReplyMarker
	}
	extRef, sendErr := adapter.Reply(ctx, target, OutboundMessage{Body: body, Kind: row.Kind, Headers: headers})
	if sendErr == nil {
		_ = f.Store.Update(ctx, row.ID, ReplySent, extRef, "", attempts)
		return nil
	}
	state := ReplyPending
	if isPermanentReplyError(sendErr) || attempts >= maxReplyAttempts {
		state = ReplyFailed
	}
	safeErr, _, scrubErr := scrubWithRedactor(sendErr.Error(), f.Redactor, f.KnownSecrets...)
	if scrubErr != nil {
		safeErr = "upstream_reply_error"
	}
	_ = f.Store.Update(ctx, row.ID, state, "", safeErr, attempts)
	return nil
}

func isPermanentReplyError(err error) bool {
	var he *HTTPStatusError
	if errors.As(err, &he) {
		return he.Status >= 400 && he.Status < 500 && he.Status != http.StatusTooManyRequests
	}
	if errors.Is(err, ErrOutboundUnconfigured) || errors.Is(err, ErrNotImplemented) || errors.Is(err, ErrUnknownSource) {
		return true
	}
	return false
}

// DispatchPending drains pending rows in creation order. A row that stays
// pending holds back the later rows of its work item, so a retried comment is
// not overtaken by one that happened after it.
func (f *ReplyFanout) DispatchPending(ctx context.Context, limit int) (int, error) {
	if f == nil || f.Store == nil {
		return 0, nil
	}
	rows, err := f.Store.ListPending(ctx, limit)
	if err != nil {
		return 0, err
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].ID < rows[j].ID })
	sent := 0
	held := map[string]bool{}
	for _, row := range rows {
		if held[row.WorkItemID] {
			continue
		}
		if err := f.Dispatch(ctx, row); err != nil {
			return sent, err
		}
		updated, gerr := f.Store.Get(ctx, row.DedupeKey)
		if gerr != nil || updated.State == ReplyPending {
			held[row.WorkItemID] = true
		} else if updated.State == ReplySent {
			sent++
		}
	}
	return sent, nil
}

// Sink adapts ReplyFanout to workitem.ReplySink (best-effort, never fails the
// work item transition). F19-F1: only replies to targets derived from a
// signature-verified delivery in DeliveryStore; never trusts client SourceRef.
type Sink struct {
	Fanout      *ReplyFanout
	Deliveries  DeliveryStore
	RepoAllowed func(ctx context.Context, workspaceID, factoryID, source, targetScope string) bool
}

var _ workitem.ReplySink = (*Sink)(nil)

func replyTargetScope(t ReplyTarget) string {
	switch t.Source {
	case "github":
		return t.Repo
	case "linear", "slack":
		if t.TeamID != "" {
			return t.TeamID
		}
		return t.Channel
	default:
		return ""
	}
}

func (s *Sink) Send(ctx context.Context, r workitem.Reply) error {
	if s == nil || s.Fanout == nil || s.Fanout.Registry == nil || s.Deliveries == nil {
		return nil
	}
	deliveryID, _ := r.SourceRef["delivery_id"].(string)
	if deliveryID == "" {
		return nil
	}
	dlv, err := s.Deliveries.Get(ctx, deliveryID)
	if err != nil || !dlv.SignatureOK || dlv.ProcessStatus == StatusRejected || dlv.Source == "manual" {
		return nil
	}
	if ws, _ := r.Refs["workspace_id"].(string); ws != "" && dlv.WorkspaceID != "" && dlv.WorkspaceID != ws {
		return nil
	}
	// One delivery can start work in several factories; its row names only the
	// first, and lists every work item that it started.
	factoryID := dlv.FactoryID
	if fac, _ := r.Refs["factory_id"].(string); fac != "" && dlv.FactoryID != "" && dlv.FactoryID != fac {
		if !slices.Contains(dlv.WorkItemIDs, r.WorkItemID) {
			return nil
		}
		factoryID = fac
	}
	adapter, err := s.Fanout.Registry.Get(dlv.Source)
	if err != nil {
		return nil
	}
	ev, err := adapter.Normalize(dlv.Payload)
	if err != nil || ev.Thread == nil || ev.Thread.Source == "" {
		return nil
	}
	target := *ev.Thread
	target.WorkspaceID = dlv.WorkspaceID
	if s.RepoAllowed != nil && !s.RepoAllowed(ctx, dlv.WorkspaceID, factoryID, target.Source, replyTargetScope(target)) {
		return nil
	}
	refBytes, err := json.Marshal(target)
	if err != nil {
		return nil
	}
	kind := r.Kind
	if kind == "" {
		kind = ReplyProgress
	}
	seq := int64(0)
	if raw, ok := r.Refs["event_seq"]; ok {
		switch v := raw.(type) {
		case int64:
			seq = v
		case int:
			seq = int64(v)
		case float64:
			seq = int64(v)
		}
	}
	chain, _ := r.Refs["authority_chain"].(string)
	_, _, err = s.Fanout.Enqueue(ctx, ReplyRow{
		WorkItemID:     r.WorkItemID,
		WorkspaceID:    dlv.WorkspaceID,
		Source:         target.Source,
		Kind:           kind,
		DedupeKey:      DedupeKey(r.WorkItemID, seq, kind),
		TargetRef:      refBytes,
		Body:           r.Body,
		EventSeq:       seq,
		AuthorityChain: chain,
	})
	// D19.6: reply errors never fail the work item transition.
	return err
}
