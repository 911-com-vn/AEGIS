// Package artifact implements F20 artifacts and record-only preview URLs
// (D7, R18): content-addressed blobs, MIME sniff allowlist, text redaction,
// revocation (410), idempotency and pr_link attribution.
package artifact

import (
	"errors"
	"time"
)

const (
	KindPlan       = "plan"
	KindScreenshot = "screenshot"
	KindRecording  = "recording"
	KindReport     = "report"
	KindPRLink     = "pr_link"
	KindPreviewURL = "preview_url"

	DefaultMaxBytes = 50 << 20 // 50 MiB
	MaxTextBytes    = 1 << 20  // 1 MiB
)

var (
	ErrTooLarge             = errors.New("artifact.too_large")
	ErrUnsupportedMediaType = errors.New("artifact.unsupported_media_type")
	ErrNotFound             = errors.New("artifact.not_found")
	ErrRevoked              = errors.New("artifact.revoked")
	ErrPurged               = errors.New("artifact.purged")
	ErrWorkItemMismatch     = errors.New("artifact.work_item_mismatch")
	ErrInvalidInput         = errors.New("artifact.invalid_input")
	ErrForbidden            = errors.New("artifact.forbidden")
	ErrURLNotAllowed        = errors.New("artifact.url_not_allowed")
	ErrQuotaExceeded        = errors.New("artifact.quota_exceeded")
)

// Artifact mirrors the artifacts table (0021).
type Artifact struct {
	ID            string         `json:"id"`
	WorkspaceID   string         `json:"workspace_id"`
	FactoryID     string         `json:"factory_id"`
	WorkItemID    string         `json:"work_item_id,omitempty"`
	StageRunID    string         `json:"stage_run_id,omitempty"`
	ImprovementID string         `json:"improvement_id,omitempty"`
	Kind          string         `json:"kind"`
	Title         string         `json:"title"`
	Description   string         `json:"description,omitempty"`
	MimeType      string         `json:"mime_type,omitempty"`
	SizeBytes     int64          `json:"size_bytes,omitempty"`
	SHA256        string         `json:"sha256,omitempty"`
	StorageKey    string         `json:"storage_key,omitempty"`
	URL           string         `json:"url,omitempty"`
	Meta          map[string]any `json:"meta"`
	CreatedBy     string         `json:"created_by"`
	CreatedAt     time.Time      `json:"created_at"`
	ExpiresAt     *time.Time     `json:"expires_at,omitempty"`
	RevokedAt     *time.Time     `json:"revoked_at,omitempty"`
	PurgedAt      *time.Time     `json:"purged_at,omitempty"`
}

func (a Artifact) IsLink() bool {
	return a.Kind == KindPRLink || a.Kind == KindPreviewURL
}

func (a Artifact) IsPurged() bool { return a.PurgedAt != nil }

func (a Artifact) IsRevoked(now time.Time) bool {
	if a.PurgedAt != nil || a.RevokedAt != nil {
		return true
	}
	return a.ExpiresAt != nil && !a.ExpiresAt.After(now)
}

// UploadInput is the normalized upload/link request (multipart or JSON).
type UploadInput struct {
	WorkspaceID   string
	FactoryID     string
	WorkItemID    string
	StageRunID    string
	ImprovementID string
	Kind          string
	Title         string
	Description   string
	ContentType   string
	URL           string
	Content       []byte
	Meta          map[string]any
	CreatedBy     string
	PrincipalID   string
	IsAdmin       bool
	Now           time.Time
	// RunID is the execution run bound to the artifact (part of the
	// capability pin, persisted as meta.run_id).
	RunID string
	// Pin enforces the F20-F5 capability scope when the artifact is uploaded
	// by a pinned capability token.
	Pin *CapabilityPin
}

// CapabilityPin is the (workspace, factory, work_item, stage_run/run) scope
// a capability token is pinned to for artifact operations (F20-F5).
type CapabilityPin struct {
	WorkspaceID string `json:"workspace_id"`
	FactoryID   string `json:"factory_id"`
	WorkItemID  string `json:"work_item_id"`
	StageRunID  string `json:"stage_run_id,omitempty"`
	RunID       string `json:"run_id,omitempty"`
}

// Complete reports whether the pin binds every mandatory scope component.
func (p CapabilityPin) Complete() bool {
	return p.WorkspaceID != "" && p.FactoryID != "" && p.WorkItemID != "" && (p.RunID != "" || p.StageRunID != "")
}

// MatchesArtifact reports whether a stored artifact belongs to the pinned scope.
func (p CapabilityPin) MatchesArtifact(a Artifact) bool {
	if p.WorkspaceID == "" || p.FactoryID == "" || p.WorkItemID == "" {
		return false
	}
	if a.WorkspaceID != p.WorkspaceID || a.FactoryID != p.FactoryID || a.WorkItemID != p.WorkItemID {
		return false
	}
	if p.StageRunID != "" && a.StageRunID != p.StageRunID {
		return false
	}
	if p.RunID != "" {
		run, _ := a.Meta["run_id"].(string)
		if run != p.RunID {
			return false
		}
	}
	if p.RunID == "" && p.StageRunID == "" {
		return false
	}
	return true
}

// ListFilter matches §6.2 query parameters.
type ListFilter struct {
	FactoryID  string
	WorkItemID string
	Kind       string
	Limit      int
	Cursor     string
}

// PRLinkInput is passed to PRUpserter when kind=pr_link is uploaded.
type PRLinkInput struct {
	Repo          string
	Number        int
	URL           string
	WorkItemID    string
	ImprovementID string
	Branch        string
	HeadSHA       string
	Title         string
}

// PRUpserter is satisfied by metrics PR projection (§5.2).
type PRUpserter interface {
	UpsertPRLink(in PRLinkInput)
}
