package artifact

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
)

// Service implements the F20 artifact lifecycle (§6.2, §6.3, R18).
type Service struct {
	Store      ArtifactStore
	Blobs      BlobStore
	Ledger     audit.Ledger
	PRs        PRUpserter
	Now        func() time.Time
	IDGen      func() string
	Authorizer func(ctx context.Context, factoryID, workItemID string) error
	// F20-F5 quotas + PR repo allowlist (optional; env-backed defaults).
	MaxCount        int
	MaxTotalBytes   int64
	PRRepoAllowlist []string
}

func (s *Service) maxCount() int {
	if s.MaxCount > 0 {
		return s.MaxCount
	}
	if raw := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_MAX_COUNT")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return 1000
}

func (s *Service) maxTotalBytes() int64 {
	if s.MaxTotalBytes > 0 {
		return s.MaxTotalBytes
	}
	if raw := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_MAX_TOTAL_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return 5 << 30
}

func (s *Service) checkQuota(ctx context.Context, factoryID string, addBytes int64) error {
	us, ok := s.Store.(interface {
		Usage(ctx context.Context, factoryID string) (int, int64, error)
	})
	if !ok {
		return nil
	}
	count, bytes, err := us.Usage(ctx, factoryID)
	if err != nil {
		return err
	}
	if max := s.maxCount(); max > 0 && count >= max {
		return ErrQuotaExceeded
	}
	if maxB := s.maxTotalBytes(); maxB > 0 && bytes+addBytes > maxB {
		return ErrQuotaExceeded
	}
	return nil
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func (s *Service) newID() string {
	if s.IDGen != nil {
		return "art_" + s.IDGen()
	}
	return "art_" + NewULID(s.now())
}

func (s *Service) appendAudit(ctx context.Context, a Artifact, principalID, action string) {
	if s.Ledger == nil {
		return
	}
	taskID := "fac:" + a.FactoryID
	if a.WorkItemID != "" {
		taskID = a.WorkItemID
	} else if a.ImprovementID != "" {
		taskID = "imp:" + a.ImprovementID
	}
	_, _ = s.Ledger.Append(ctx, audit.Event{
		OccurredAt:  s.now(),
		WorkspaceID: a.WorkspaceID,
		TaskID:      taskID,
		PrincipalID: principalID,
		Action:      action,
		Outcome:     "ok",
	})
}

// Upload stores a blob or records a link/idempotency replay.
func (s *Service) Upload(ctx context.Context, in UploadInput, idempotencyKey string) (Artifact, bool, error) {
	if s.Store == nil || s.Blobs == nil {
		return Artifact{}, false, ErrInvalidInput
	}
	if !validKind(in.Kind) {
		return Artifact{}, false, ErrInvalidInput
	}
	// F20-F5: a capability pin binds the upload to exactly one
	// (workspace, factory, work_item, stage_run/run) scope.
	if in.Pin != nil {
		pin := *in.Pin
		if !pin.Complete() {
			return Artifact{}, false, ErrForbidden
		}
		if pin.WorkspaceID != in.WorkspaceID || pin.FactoryID != in.FactoryID {
			return Artifact{}, false, ErrForbidden
		}
		if in.WorkItemID != "" && in.WorkItemID != pin.WorkItemID {
			return Artifact{}, false, ErrForbidden
		}
		in.WorkItemID = pin.WorkItemID
		if pin.StageRunID != "" {
			if in.StageRunID != "" && in.StageRunID != pin.StageRunID {
				return Artifact{}, false, ErrForbidden
			}
			in.StageRunID = pin.StageRunID
		}
		if pin.RunID != "" {
			if in.RunID != "" && in.RunID != pin.RunID {
				return Artifact{}, false, ErrForbidden
			}
			in.RunID = pin.RunID
		}
	}
	if s.Authorizer != nil && in.WorkItemID != "" {
		if err := s.Authorizer(ctx, in.FactoryID, in.WorkItemID); err != nil {
			return Artifact{}, false, err
		}
	}
	if idempotencyKey != "" {
		if existing, err := s.Store.ByIdempotencyKey(ctx, in.FactoryID, idempotencyKey); err == nil {
			if in.Pin != nil && !in.Pin.MatchesArtifact(existing) {
				return Artifact{}, false, ErrForbidden
			}
			return existing, true, nil
		}
	}
	meta := map[string]any{}
	for k, v := range in.Meta {
		meta[k] = v
	}
	if in.RunID != "" {
		meta["run_id"] = in.RunID
	}
	now := s.now()
	a := Artifact{
		WorkspaceID:   in.WorkspaceID,
		FactoryID:     in.FactoryID,
		WorkItemID:    in.WorkItemID,
		StageRunID:    in.StageRunID,
		ImprovementID: in.ImprovementID,
		Kind:          in.Kind,
		Title:         in.Title,
		Description:   in.Description,
		Meta:          meta,
		CreatedBy:     in.CreatedBy,
		CreatedAt:     now,
	}
	switch in.Kind {
	case KindPRLink:
		if in.URL == "" {
			if raw, ok := meta["url"].(string); ok {
				in.URL = raw
			}
		}
		// F20-F5: verify the canonical https://github.com/<owner>/<repo>/pull/<n>
		// form and reject caller meta that disagrees. Attribution comes only
		// from the parsed canonical URL.
		ref, err := ParsePRLinkURL(in.URL)
		if err != nil {
			return Artifact{}, false, err
		}
		if len(s.PRRepoAllowlist) > 0 && !repoInAllowlist(ref.Repo, s.PRRepoAllowlist) {
			return Artifact{}, false, ErrURLNotAllowed
		}
		if rawRepo, ok := meta["repo"].(string); ok && strings.TrimSpace(rawRepo) != "" &&
			!strings.EqualFold(strings.TrimSpace(rawRepo), ref.Repo) {
			return Artifact{}, false, ErrInvalidInput
		}
		if n, ok := metaNumber(meta["number"]); ok && n != ref.Number {
			return Artifact{}, false, ErrInvalidInput
		}
		if a.WorkItemID == "" && a.ImprovementID == "" {
			return Artifact{}, false, ErrInvalidInput
		}
		a.URL = ref.CanonicalURL
		a.Meta["repo"] = ref.Repo
		a.Meta["number"] = ref.Number
		if exp, ok := meta["expires_at"].(string); ok {
			if t, err := time.Parse(time.RFC3339, exp); err == nil {
				a.ExpiresAt = &t
			}
		}
		if err := s.checkQuota(ctx, a.FactoryID, 0); err != nil {
			return Artifact{}, false, err
		}
		a.ID = s.newID()
		s.upsertPR(ctx, a, ref, meta)
		if err := s.Store.Create(ctx, a); err != nil {
			return Artifact{}, false, err
		}
	case KindPreviewURL:
		if in.URL == "" {
			if raw, ok := meta["url"].(string); ok {
				in.URL = raw
			}
		}
		if err := ValidateURL(in.URL); err != nil {
			return Artifact{}, false, err
		}
		if a.WorkItemID == "" {
			return Artifact{}, false, ErrInvalidInput
		}
		a.URL = in.URL
		if exp, ok := meta["expires_at"].(string); ok {
			if t, err := time.Parse(time.RFC3339, exp); err == nil {
				a.ExpiresAt = &t
			}
		}
		if err := s.checkQuota(ctx, a.FactoryID, 0); err != nil {
			return Artifact{}, false, err
		}
		a.ID = s.newID()
		if err := s.Store.Create(ctx, a); err != nil {
			return Artifact{}, false, err
		}
	default:
		if a.WorkItemID == "" {
			return Artifact{}, false, ErrInvalidInput
		}
		if len(in.Content) > 0 {
			data, mime, redacted, err := Inspect(in.Kind, in.ContentType, in.Content)
			if err != nil {
				return Artifact{}, false, err
			}
			sum := sha256.Sum256(data)
			sha := hex.EncodeToString(sum[:])
			if existing, err := s.Store.BySHA256(ctx, in.FactoryID, sha); err == nil &&
				existing.Kind == in.Kind && existing.WorkItemID == in.WorkItemID &&
				existing.StageRunID == in.StageRunID {
				if in.Pin != nil && !in.Pin.MatchesArtifact(existing) {
					return Artifact{}, false, ErrForbidden
				}
				if idempotencyKey != "" {
					_ = s.Store.SaveIdempotencyKey(ctx, in.FactoryID, idempotencyKey, existing.ID)
				}
				return existing, true, nil
			}
			if err := s.checkQuota(ctx, a.FactoryID, int64(len(data))); err != nil {
				return Artifact{}, false, err
			}
			if err := s.Blobs.Put(ctx, sha, data); err != nil {
				return Artifact{}, false, err
			}
			a.SHA256 = sha
			a.StorageKey = sha
			a.MimeType = mime
			a.SizeBytes = int64(len(data))
			if redacted {
				a.Meta["redacted"] = true
			}
		} else {
			// URL-backed report (metadata only).
			if in.Kind != KindReport {
				return Artifact{}, false, ErrInvalidInput
			}
			if err := ValidateURL(in.URL); err != nil {
				return Artifact{}, false, err
			}
			a.URL = in.URL
			a.Meta["redacted"] = true
			if err := s.checkQuota(ctx, a.FactoryID, 0); err != nil {
				return Artifact{}, false, err
			}
		}
		a.ID = s.newID()
		if err := s.Store.Create(ctx, a); err != nil {
			return Artifact{}, false, err
		}
	}
	if idempotencyKey != "" {
		_ = s.Store.SaveIdempotencyKey(ctx, in.FactoryID, idempotencyKey, a.ID)
	}
	s.appendAudit(ctx, a, in.PrincipalID, "artifact.created")
	return a, false, nil
}

func repoInAllowlist(repo string, allow []string) bool {
	for _, entry := range allow {
		e := strings.TrimSpace(entry)
		if e == "" {
			continue
		}
		if strings.EqualFold(e, repo) {
			return true
		}
		if strings.HasSuffix(e, "/*") {
			prefix := strings.ToLower(strings.TrimSuffix(e, "*"))
			if strings.HasPrefix(strings.ToLower(repo)+"/", prefix) {
				return true
			}
		}
	}
	return false
}

func metaNumber(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case string:
		i, err := strconv.Atoi(strings.TrimSpace(n))
		return i, err == nil
	default:
		return 0, false
	}
}

func (s *Service) upsertPR(ctx context.Context, a Artifact, ref PRLinkRef, meta map[string]any) {
	if s.PRs == nil {
		return
	}
	branch, _ := meta["branch"].(string)
	headSHA, _ := meta["head_sha"].(string)
	s.PRs.UpsertPRLink(PRLinkInput{
		Repo: ref.Repo, Number: ref.Number, URL: a.URL,
		WorkItemID: a.WorkItemID, ImprovementID: a.ImprovementID,
		Branch: branch, HeadSHA: headSHA, Title: a.Title,
	})
	_ = ctx
}

func (s *Service) Get(ctx context.Context, id string) (Artifact, error) {
	a, err := s.Store.Get(ctx, id)
	if err != nil {
		return Artifact{}, err
	}
	if a.IsPurged() {
		return Artifact{}, ErrPurged
	}
	if a.IsRevoked(s.now()) {
		return Artifact{}, ErrRevoked
	}
	return a, nil
}

// List returns non-revoked artifacts for a factory (newest first).
func (s *Service) List(ctx context.Context, f ListFilter) ([]Artifact, string, error) {
	if f.Limit <= 0 || f.Limit > 200 {
		f.Limit = 50
	}
	return s.Store.List(ctx, f)
}

// validateLinkURL re-validates a stored link before any caller can redirect
// to it (F20-F5 defense in depth).
func validateLinkURL(a Artifact) error {
	if err := ValidateURL(a.URL); err != nil {
		return ErrURLNotAllowed
	}
	if a.Kind == KindPRLink {
		ref, err := ParsePRLinkURL(a.URL)
		if err != nil || ref.CanonicalURL != a.URL {
			return ErrURLNotAllowed
		}
	}
	return nil
}

// Content opens the blob (or returns a redirect URL for link kinds).
func (s *Service) Content(ctx context.Context, id string) (Artifact, io.ReadCloser, string, string, error) {
	a, err := s.Get(ctx, id)
	if err != nil {
		return Artifact{}, nil, "", "", err
	}
	if a.IsLink() || a.URL != "" {
		if a.URL == "" {
			return Artifact{}, nil, "", "", ErrNotFound
		}
		if err := validateLinkURL(a); err != nil {
			return Artifact{}, nil, "", "", err
		}
		return a, nil, "", "", nil
	}
	if a.StorageKey == "" {
		return Artifact{}, nil, "", "", ErrNotFound
	}
	r, err := s.Blobs.Get(ctx, a.StorageKey)
	if err != nil {
		return Artifact{}, nil, "", "", err
	}
	mime := a.MimeType
	if mime == "" {
		mime = "application/octet-stream"
	}
	return a, r, mime, ContentDisposition(mime, a.Title), nil
}

// Revoke marks an artifact revoked (creator or admin only).
func (s *Service) Revoke(ctx context.Context, id, principalID string, isAdmin bool) (Artifact, error) {
	a, err := s.Store.Get(ctx, id)
	if err != nil {
		return Artifact{}, err
	}
	if a.IsRevoked(s.now()) {
		return Artifact{}, ErrRevoked
	}
	if !isAdmin && principalID != a.CreatedBy {
		return Artifact{}, ErrForbidden
	}
	now := s.now()
	revoked, err := s.Store.Revoke(ctx, id, now)
	if err != nil {
		return Artifact{}, err
	}
	// F20-F5: drop the blob when no active artifact references it.
	if derr := s.maybeDeleteBlob(ctx, revoked.StorageKey); derr != nil {
		return Artifact{}, derr
	}
	s.appendAudit(ctx, revoked, principalID, "artifact.revoked")
	return revoked, nil
}

// Purge hard-deletes the physical blob and marks purged_at (admin-only,
// F20-Δ1). Content after purge returns 410; metadata row remains for audit.
func (s *Service) Purge(ctx context.Context, id, principalID string, isAdmin bool) (Artifact, error) {
	if !isAdmin {
		return Artifact{}, ErrForbidden
	}
	a, err := s.Store.Get(ctx, id)
	if err != nil {
		return Artifact{}, err
	}
	if a.IsPurged() {
		return Artifact{}, ErrPurged
	}
	// Mark purged first so the row no longer counts as an active reference,
	// then delete the blob when no other artifact still points at it.
	purged, err := s.Store.Purge(ctx, id, s.now())
	if err != nil {
		return Artifact{}, err
	}
	if derr := s.maybeDeleteBlob(ctx, purged.StorageKey); derr != nil {
		return Artifact{}, derr
	}
	s.appendAudit(ctx, purged, principalID, "artifact.purged")
	return purged, nil
}

// maybeDeleteBlob deletes the content-addressed blob only when the store can
// confirm no active artifact references the same sha256 (F20-F5 GC).
func (s *Service) maybeDeleteBlob(ctx context.Context, key string) error {
	if key == "" || s.Blobs == nil {
		return nil
	}
	if cs, ok := s.Store.(interface {
		CountActiveBySHA(ctx context.Context, sha string) (int, error)
	}); ok {
		n, err := cs.CountActiveBySHA(ctx, key)
		if err != nil {
			return err
		}
		if n > 0 {
			return nil
		}
	}
	return s.Blobs.Delete(ctx, key)
}

// GC expires artifacts past expires_at, marks them revoked and deletes blobs
// that are no longer referenced (F20-F5). It is safe to call repeatedly.
func (s *Service) GC(ctx context.Context) (int, error) {
	es, ok := s.Store.(interface {
		Expire(ctx context.Context, now time.Time) ([]Artifact, error)
	})
	if !ok {
		return 0, nil
	}
	expired, err := es.Expire(ctx, s.now())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, a := range expired {
		if derr := s.maybeDeleteBlob(ctx, a.StorageKey); derr != nil {
			return n, derr
		}
		n++
	}
	return n, nil
}

func validKind(k string) bool {
	switch k {
	case KindPlan, KindScreenshot, KindRecording, KindReport, KindPRLink, KindPreviewURL:
		return true
	default:
		return false
	}
}

// NewULID returns a 26-char Crockford base32 ULID for art_/ms_ IDs.
func NewULID(now time.Time) string {
	const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"
	out := make([]byte, 26)
	ts := uint64(now.UnixMilli())
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[ts&0x1f]
		ts >>= 5
	}
	var b [10]byte
	_, _ = rand.Read(b[:])
	for i := 0; i < 16; i++ {
		out[10+i] = alphabet[int(b[i/2])>>(4*(1-i%2))&0x1f]
	}
	return string(out)
}
