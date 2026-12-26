// Package router - F20 Self-improvement + Metrics + Artifacts HTTP routes.
//
// Mounted on /api/v1 with the same bearer + audit + workspace-scope chain as
// F15/F16 (R1, R18, R29). No public routes are added.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/capability"
	"github.com/aegis/aegis/internal/factory/artifact"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/metrics"
	"github.com/aegis/aegis/internal/factory/selfimprove"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/aegis/aegis/internal/factory/workitem"
	"github.com/gofiber/fiber/v3"
)

// F20Deps carries the F20 subsystems. Nil fields degrade individual endpoints
// to 503 without mounting anonymous routes.
type F20Deps struct {
	Factories interface {
		GetFactory(ctx context.Context, factoryID string) (definition.Factory, error)
	}
	WorkItems interface {
		Get(ctx context.Context, workItemID string) (workitem.WorkItem, error)
	}
	Metrics          *metrics.Service
	SelfImprove      *selfimprove.Engine
	SelfImproveStore selfimprove.Store
	Reviewers        selfimprove.MemberProvider
	Artifacts        *artifact.Service
	Approvals        ApprovalStore
	// F20-F5: verifies X-Aegis-Capability tokens pinned to one artifact
	// scope (workspace/factory/work_item/stage_run/run). Nil fails closed
	// when a capability header is presented.
	CapabilityVerifier interface {
		Verify(ctx context.Context, raw string) (capability.Claims, error)
	}
	// F20-Δ1: per-member rolling spend ceiling. When nil and AEGIS_PG_DSN is set,
	// a Postgres-backed Checker is created on registration.
	SpendLimits *spendlimit.Checker
}

// RegisterF20Routes mounts every F20 endpoint behind bearer auth + audit +
// workspace scoping (§7, R1, R29).
func RegisterF20Routes(g fiber.Router, ledger audit.Ledger, deps F20Deps) {
	if g == nil {
		return
	}
	if ledger == nil {
		ledger = audit.NoopLedger{}
	}
	h := factoryHandler

	g.Get("/factories/:id/metrics", h(func(c fiber.Ctx) error { return f20Metrics(c, deps) }))
	g.Get("/factories/:id/improvements", h(func(c fiber.Ctx) error { return f20ImprovementList(c, deps) }))
	g.Get("/improvements/:id", h(func(c fiber.Ctx) error { return f20ImprovementGet(c, deps) }))
	g.Post("/factories/:id/improvements", h(func(c fiber.Ctx) error { return f20ImprovementRunNow(c, deps) }))
	g.Get("/factories/:id/artifacts", h(func(c fiber.Ctx) error { return f20ArtifactList(c, deps) }))
	g.Post("/factories/:id/artifacts", h(func(c fiber.Ctx) error { return f20ArtifactUpload(c, deps) }))
	g.Get("/artifacts/:id", h(func(c fiber.Ctx) error { return f20ArtifactGet(c, deps) }))
	g.Get("/artifacts/:id/content", h(func(c fiber.Ctx) error { return f20ArtifactContent(c, deps) }))
	g.Post("/artifacts/:id/revoke", h(func(c fiber.Ctx) error { return f20ArtifactRevoke(c, deps) }))
	g.Post("/artifacts/:id/purge", h(func(c fiber.Ctx) error { return f20ArtifactPurge(c, deps) }))
	g.Get("/workspaces/:id/spend-limits", h(func(c fiber.Ctx) error { return f20SpendLimitsGet(c, deps, ledger) }))
	g.Put("/workspaces/:id/spend-limits", h(func(c fiber.Ctx) error { return f20SpendLimitsPut(c, deps, ledger) }))
}

func f20Err(status int, code string) error {
	return factoryHTTPError{status: status, code: code}
}

func f20Principal(c fiber.Ctx) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(c)
	if !ok || p.ID == "" {
		return auth.Principal{}, f20Err(http.StatusUnauthorized, "unauthorized")
	}
	return p, nil
}

func f20Factory(c fiber.Ctx, deps F20Deps, id string, p auth.Principal) (definition.Factory, error) {
	if deps.Factories == nil || !definition.IsValidFactoryID(id) {
		return definition.Factory{}, f20Err(http.StatusNotFound, "factory.not_found")
	}
	f, err := deps.Factories.GetFactory(c.Context(), id)
	if err != nil || !p.HasWorkspaceAccess(f.WorkspaceID) {
		return definition.Factory{}, f20Err(http.StatusNotFound, "factory.not_found")
	}
	c.Locals("audit.workspace_id", f.WorkspaceID)
	return f, nil
}

func f20IsAdmin(p auth.Principal) bool {
	if p.Kind != auth.KindHuman {
		return false
	}
	for _, g := range p.Groups {
		low := strings.ToLower(g)
		if low == "admin" || low == "owner" || strings.HasSuffix(low, ":admin") || strings.HasSuffix(low, ":owner") {
			return true
		}
	}
	for _, f := range p.Flags {
		if f == "admin" || f == "owner" || f == "agent.admin.console" {
			return true
		}
	}
	return false
}

func f20Limit(raw string, max int) int {
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return 20
	}
	if n > max {
		return max
	}
	return n
}

func f20ParseWindow(c fiber.Ctx) (time.Time, time.Time, string, bool, error) {
	to := time.Now().UTC()
	if raw := c.Query("to"); raw != "" {
		t, err := parseF20Time(raw)
		if err != nil {
			return time.Time{}, time.Time{}, "", false, f20Err(http.StatusBadRequest, "metrics.bad_range")
		}
		to = t.UTC()
	}
	from := to.Add(-30 * 24 * time.Hour)
	if raw := c.Query("from"); raw != "" {
		t, err := parseF20Time(raw)
		if err != nil {
			return time.Time{}, time.Time{}, "", false, f20Err(http.StatusBadRequest, "metrics.bad_range")
		}
		from = t.UTC()
	}
	granularity := c.Query("granularity")
	if granularity == "" {
		granularity = "day"
	}
	refresh := c.Query("refresh") == "1" || strings.EqualFold(c.Query("refresh"), "true")
	return from, to, granularity, refresh, nil
}

func parseF20Time(raw string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339, "2006-01-02", time.RFC3339Nano} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid time %q", raw)
}

func f20Metrics(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	f, err := f20Factory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	from, to, granularity, refresh, err := f20ParseWindow(c)
	if err != nil {
		return err
	}
	if deps.Metrics == nil {
		return f20Err(http.StatusServiceUnavailable, "metrics.unavailable")
	}
	env, err := deps.Metrics.Get(c.Context(), f.ID, from, to, granularity, refresh)
	switch {
	case errors.Is(err, metrics.ErrBadRange):
		return f20Err(http.StatusBadRequest, "metrics.bad_range")
	case errors.Is(err, metrics.ErrRangeTooLarge):
		return f20Err(http.StatusUnprocessableEntity, "metrics.range_too_large")
	case errors.Is(err, metrics.ErrBadGranularity):
		return f20Err(http.StatusUnprocessableEntity, "metrics.bad_granularity")
	case errors.Is(err, metrics.ErrRefreshThrottled):
		return f20Err(http.StatusTooManyRequests, "metrics.refresh_throttled")
	case err != nil:
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(env)
}

func f20ImprovementList(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	f, err := f20Factory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	if deps.SelfImproveStore == nil {
		return f20Err(http.StatusServiceUnavailable, "self_improvement.unavailable")
	}
	items, next, err := deps.SelfImproveStore.ListProposals(c.Context(), f.ID,
		c.Query("status"), c.Query("worker_slug"), c.Query("cursor"), f20Limit(c.Query("limit"), 200))
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	resp := fiber.Map{"items": items}
	if next != "" {
		resp["next_cursor"] = next
	}
	return c.JSON(resp)
}

func f20ImprovementGet(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	if deps.SelfImproveStore == nil {
		return f20Err(http.StatusServiceUnavailable, "self_improvement.unavailable")
	}
	proposal, err := deps.SelfImproveStore.GetProposal(c.Context(), c.Params("id"))
	if err != nil {
		return f20Err(http.StatusNotFound, "improvement.not_found")
	}
	if _, err := f20Factory(c, deps, proposal.FactoryID, p); err != nil {
		return f20Err(http.StatusNotFound, "improvement.not_found")
	}
	failures, _ := deps.SelfImproveStore.ListFailures(c.Context(), proposal.ID)
	return c.JSON(fiber.Map{
		"proposal":           proposal,
		"regressions":        failures,
		"regression_section": proposal.RegressionSection,
		"approval_id":        proposal.ApprovalID,
		"diff_patch":         proposal.DiffPatch,
		"decision_blocked":   f20DecisionBlocked(c.Context(), deps, p, proposal),
	})
}

// f20DecisionBlocked says why the caller cannot decide an open proposal, so the
// console can tell them who has to. Empty means they can, or nothing is open.
func f20DecisionBlocked(ctx context.Context, deps F20Deps, p auth.Principal, pv selfimprove.Proposal) string {
	if pv.Status != selfimprove.StatusProposed {
		return ""
	}
	if p.ID == pv.CreatedBy {
		return "self_approval"
	}
	if deps.Reviewers == nil {
		if authz.HasAdminFlag(p) && p.HasWorkspaceAccess(pv.WorkspaceID) {
			return ""
		}
		return "reviewer_not_eligible"
	}
	members, err := deps.Reviewers.ReviewerPool(ctx, pv.WorkspaceID, pv.ReviewerType, nil)
	if err != nil || !selfimprove.IsEligibleDecider(p, pv.ReviewerType, nil, members) {
		return "reviewer_not_eligible"
	}
	return ""
}

func f20ImprovementRunNow(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	if !f20IsAdmin(p) {
		return f20Err(http.StatusForbidden, "improvements.admin_required")
	}
	f, err := f20Factory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	var body struct {
		Trigger string `json:"trigger"`
	}
	if len(c.Body()) > 0 && json.Unmarshal(c.Body(), &body) != nil {
		return f20Err(http.StatusBadRequest, "improvements.bad_request")
	}
	if body.Trigger != "manual" {
		return f20Err(http.StatusBadRequest, "improvements.bad_request")
	}
	if deps.SelfImprove == nil {
		return f20Err(http.StatusServiceUnavailable, "self_improvement.unavailable")
	}
	proposals, runIDs, err := deps.SelfImprove.Tick(c.Context(), selfimprove.TickInput{
		WorkspaceID: f.WorkspaceID, FactoryID: f.ID, Trigger: "manual", Principal: p,
	})
	if err != nil {
		// F20-F4: manual Run now is rate limited and subject to the daily
		// proposal/budget caps; surface a retry hint instead of a 500.
		var qe *selfimprove.QuotaError
		if errors.As(err, &qe) {
			retry := qe.RetryAfterSeconds()
			c.Set("Retry-After", strconv.Itoa(retry))
			return c.Status(http.StatusTooManyRequests).JSON(fiber.Map{
				"error": qe.Code, "code": qe.Code, "retry_after": retry,
			})
		}
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	if len(proposals) == 0 {
		return c.JSON(fiber.Map{"proposals": []any{}})
	}
	summaries := make([]fiber.Map, 0, len(proposals))
	for _, pr := range proposals {
		summaries = append(summaries, fiber.Map{
			"id": pr.ID, "worker_slug": pr.WorkerSlug, "failure_count": pr.FailureCount, "status": pr.Status,
		})
	}
	return c.Status(http.StatusAccepted).JSON(fiber.Map{"proposals": summaries, "run_ids": runIDs})
}

func f20WorkItemBelongs(deps F20Deps, factoryID, workItemID string) error {
	if workItemID == "" || deps.WorkItems == nil {
		return nil
	}
	wi, err := deps.WorkItems.Get(context.Background(), workItemID)
	if err != nil || wi.FactoryID != factoryID {
		return artifact.ErrWorkItemMismatch
	}
	return nil
}

func f20ArtifactService(deps F20Deps) (*artifact.Service, error) {
	if deps.Artifacts == nil {
		return nil, f20Err(http.StatusServiceUnavailable, "artifact.unavailable")
	}
	return deps.Artifacts, nil
}

func f20ArtifactList(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	f, err := f20Factory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	svc, err := f20ArtifactService(deps)
	if err != nil {
		return err
	}
	// F20-F5: expire + GC blobs no longer referenced before listing/quotas.
	_, _ = svc.GC(c.Context())
	pin, err := f20CapabilityPin(c, deps, p)
	if err != nil {
		return err
	}
	workItemFilter := c.Query("work_item_id")
	if pin != nil {
		if pin.WorkspaceID != f.WorkspaceID || pin.FactoryID != f.ID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		if workItemFilter != "" && workItemFilter != pin.WorkItemID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		workItemFilter = pin.WorkItemID
	}
	items, next, err := svc.List(c.Context(), artifact.ListFilter{
		FactoryID: f.ID, WorkItemID: workItemFilter, Kind: c.Query("kind"),
		Limit: f20Limit(c.Query("limit"), 200), Cursor: c.Query("cursor"),
	})
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	resp := fiber.Map{"items": items}
	if next != "" {
		resp["next_cursor"] = next
	}
	return c.JSON(resp)
}

type f20JSONUpload struct {
	Kind          string         `json:"kind"`
	WorkItemID    string         `json:"work_item_id"`
	StageRunID    string         `json:"stage_run_id"`
	RunID         string         `json:"run_id"`
	ImprovementID string         `json:"improvement_id"`
	Title         string         `json:"title"`
	Description   string         `json:"description"`
	URL           string         `json:"url"`
	Content       string         `json:"content"`
	Meta          map[string]any `json:"meta"`
}

func f20ArtifactUpload(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	f, err := f20Factory(c, deps, c.Params("id"), p)
	if err != nil {
		return err
	}
	svc, err := f20ArtifactService(deps)
	if err != nil {
		return err
	}
	in := artifact.UploadInput{
		WorkspaceID: f.WorkspaceID, FactoryID: f.ID,
		CreatedBy: p.ID, PrincipalID: p.ID, IsAdmin: f20IsAdmin(p),
	}
	ct := strings.ToLower(c.Get("Content-Type"))
	if strings.HasPrefix(ct, "multipart/form-data") {
		form, ferr := c.MultipartForm()
		if ferr != nil {
			return f20Err(http.StatusBadRequest, "artifact.invalid_input")
		}
		in.Kind = c.FormValue("kind")
		in.WorkItemID = c.FormValue("work_item_id")
		in.StageRunID = c.FormValue("stage_run_id")
		in.RunID = c.FormValue("run_id")
		in.Title = c.FormValue("title")
		in.Description = c.FormValue("description")
		if raw := c.FormValue("meta"); raw != "" {
			_ = json.Unmarshal([]byte(raw), &in.Meta)
		}
		if files := form.File["file"]; len(files) > 0 {
			fh, oerr := files[0].Open()
			if oerr != nil {
				return f20Err(http.StatusBadRequest, "artifact.invalid_input")
			}
			data, rerr := io.ReadAll(io.LimitReader(fh, artifact.MaxBytes()+1))
			_ = fh.Close()
			if rerr != nil {
				return f20Err(http.StatusBadRequest, "artifact.invalid_input")
			}
			in.Content = data
			in.ContentType = files[0].Header.Get("Content-Type")
		}
	} else {
		var req f20JSONUpload
		if json.Unmarshal(c.Body(), &req) != nil {
			return f20Err(http.StatusBadRequest, "artifact.invalid_input")
		}
		in.Kind, in.WorkItemID, in.StageRunID = req.Kind, req.WorkItemID, req.StageRunID
		in.RunID = req.RunID
		in.ImprovementID, in.Title, in.Description = req.ImprovementID, req.Title, req.Description
		in.URL, in.Content, in.Meta = req.URL, []byte(req.Content), req.Meta
		in.ContentType = "text/markdown"
	}
	// F20-F5: capability pin scopes the upload to one factory/work item/run.
	pin, err := f20CapabilityPin(c, deps, p)
	if err != nil {
		return err
	}
	if pin != nil {
		if pin.WorkspaceID != f.WorkspaceID || pin.FactoryID != f.ID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		if in.WorkItemID != "" && in.WorkItemID != pin.WorkItemID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		if in.StageRunID != "" && pin.StageRunID != "" && in.StageRunID != pin.StageRunID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		if in.RunID != "" && pin.RunID != "" && in.RunID != pin.RunID {
			return f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		in.Pin = pin
		in.WorkItemID = pin.WorkItemID
		if pin.StageRunID != "" {
			in.StageRunID = pin.StageRunID
		}
		if pin.RunID != "" {
			in.RunID = pin.RunID
		}
	}
	if err := f20WorkItemBelongs(deps, f.ID, in.WorkItemID); err != nil {
		return f20Err(http.StatusBadRequest, "artifact.work_item_mismatch")
	}
	_, _ = svc.GC(c.Context())
	a, replay, err := svc.Upload(c.Context(), in, c.Get("Idempotency-Key"))
	if err != nil {
		return f20ArtifactErr(err)
	}
	if replay {
		return c.JSON(fiber.Map{"artifact": a})
	}
	return c.Status(http.StatusCreated).JSON(fiber.Map{"artifact": a})
}

func f20ArtifactErr(err error) error {
	switch {
	case errors.Is(err, artifact.ErrTooLarge):
		return f20Err(http.StatusRequestEntityTooLarge, "artifact.too_large")
	case errors.Is(err, artifact.ErrUnsupportedMediaType):
		return f20Err(http.StatusUnsupportedMediaType, "artifact.unsupported_media_type")
	case errors.Is(err, artifact.ErrRevoked):
		return f20Err(http.StatusGone, "artifact.revoked")
	case errors.Is(err, artifact.ErrPurged):
		return f20Err(http.StatusGone, "artifact.purged")
	case errors.Is(err, artifact.ErrWorkItemMismatch):
		return f20Err(http.StatusBadRequest, "artifact.work_item_mismatch")
	case errors.Is(err, artifact.ErrForbidden):
		return f20Err(http.StatusForbidden, "artifact.forbidden")
	case errors.Is(err, artifact.ErrNotFound):
		return f20Err(http.StatusNotFound, "artifact.not_found")
	case errors.Is(err, artifact.ErrInvalidInput):
		return f20Err(http.StatusBadRequest, "artifact.invalid_input")
	case errors.Is(err, artifact.ErrURLNotAllowed):
		return f20Err(http.StatusBadRequest, "artifact.url_not_allowed")
	case errors.Is(err, artifact.ErrQuotaExceeded):
		return f20Err(http.StatusTooManyRequests, "artifact.quota_exceeded")
	default:
		return err
	}
}

// f20CapabilityPin resolves the F20-F5 capability scope from either the
// X-Aegis-Capability JWT header (verified; subject must be the caller) or
// cap.* principal flags. It fails closed when a capability is present but
// unpinned or unverifiable.
func f20CapabilityPin(c fiber.Ctx, deps F20Deps, p auth.Principal) (*artifact.CapabilityPin, error) {
	if raw := strings.TrimSpace(c.Get("X-Aegis-Capability")); raw != "" {
		if deps.CapabilityVerifier == nil {
			return nil, f20Err(http.StatusForbidden, "artifact.capability_unverifiable")
		}
		claims, err := deps.CapabilityVerifier.Verify(c.Context(), raw)
		if err != nil {
			return nil, f20Err(http.StatusUnauthorized, "artifact.capability_invalid")
		}
		if claims.Subject != p.ID || claims.Workspace == "" || !p.HasWorkspaceAccess(claims.Workspace) {
			return nil, f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
		}
		pin := &artifact.CapabilityPin{
			WorkspaceID: claims.Workspace,
			FactoryID:   claims.FactoryID,
			WorkItemID:  claims.WorkItemID,
			StageRunID:  claims.StageRunID,
			RunID:       claims.RunID,
		}
		if !pin.Complete() {
			return nil, f20Err(http.StatusForbidden, "artifact.capability_unpinned")
		}
		return pin, nil
	}
	var ws, fac, wi, sr, run string
	hasFlag := false
	for _, f := range p.Flags {
		switch {
		case strings.HasPrefix(f, "cap.workspace:"):
			ws = strings.TrimPrefix(f, "cap.workspace:")
			hasFlag = true
		case strings.HasPrefix(f, "cap.factory:"):
			fac = strings.TrimPrefix(f, "cap.factory:")
			hasFlag = true
		case strings.HasPrefix(f, "cap.work_item:"):
			wi = strings.TrimPrefix(f, "cap.work_item:")
			hasFlag = true
		case strings.HasPrefix(f, "cap.stage_run:"):
			sr = strings.TrimPrefix(f, "cap.stage_run:")
			hasFlag = true
		case strings.HasPrefix(f, "cap.run:"):
			run = strings.TrimPrefix(f, "cap.run:")
			hasFlag = true
		}
	}
	if !hasFlag {
		return nil, nil
	}
	if ws == "" || !p.HasWorkspaceAccess(ws) {
		return nil, f20Err(http.StatusForbidden, "artifact.capability_scope_denied")
	}
	pin := &artifact.CapabilityPin{WorkspaceID: ws, FactoryID: fac, WorkItemID: wi, StageRunID: sr, RunID: run}
	if !pin.Complete() {
		return nil, f20Err(http.StatusForbidden, "artifact.capability_unpinned")
	}
	return pin, nil
}

func f20ScopedArtifact(c fiber.Ctx, deps F20Deps, p auth.Principal) (artifact.Artifact, error) {
	svc, err := f20ArtifactService(deps)
	if err != nil {
		return artifact.Artifact{}, err
	}
	a, err := svc.Get(c.Context(), c.Params("id"))
	if err != nil {
		return artifact.Artifact{}, f20ArtifactErr(err)
	}
	if !p.HasWorkspaceAccess(a.WorkspaceID) {
		return artifact.Artifact{}, f20Err(http.StatusNotFound, "artifact.not_found")
	}
	pin, err := f20CapabilityPin(c, deps, p)
	if err != nil {
		return artifact.Artifact{}, err
	}
	if pin != nil && !pin.MatchesArtifact(a) {
		return artifact.Artifact{}, f20Err(http.StatusNotFound, "artifact.not_found")
	}
	c.Locals("audit.workspace_id", a.WorkspaceID)
	return a, nil
}

func f20ArtifactGet(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	a, err := f20ScopedArtifact(c, deps, p)
	if err != nil {
		return err
	}
	return c.JSON(fiber.Map{"artifact": a})
}

func f20ArtifactContent(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	if _, err := f20ScopedArtifact(c, deps, p); err != nil {
		return err
	}
	svc, _ := f20ArtifactService(deps)
	a, body, mime, disp, err := svc.Content(c.Context(), c.Params("id"))
	if err != nil {
		if errors.Is(err, artifact.ErrURLNotAllowed) {
			return f20Err(http.StatusConflict, "artifact.link_untrusted")
		}
		return f20ArtifactErr(err)
	}
	c.Set("X-Content-Type-Options", "nosniff")
	c.Set("Cache-Control", "private, no-store")
	if a.IsLink() || a.URL != "" {
		if a.URL == "" {
			return f20Err(http.StatusNotFound, "artifact.not_found")
		}
		// F20-F5: never 302 to a link that fails the URL/PR canonical policy.
		if err := artifact.ValidateURL(a.URL); err != nil {
			return f20Err(http.StatusConflict, "artifact.link_untrusted")
		}
		if a.Kind == artifact.KindPRLink {
			if ref, perr := artifact.ParsePRLinkURL(a.URL); perr != nil || ref.CanonicalURL != a.URL {
				return f20Err(http.StatusConflict, "artifact.link_untrusted")
			}
		}
		c.Set("Referrer-Policy", "no-referrer")
		return c.Redirect().Status(http.StatusFound).To(a.URL)
	}
	c.Set("Content-Type", mime)
	c.Set("Content-Disposition", disp)
	if body == nil {
		return f20Err(http.StatusNotFound, "artifact.not_found")
	}
	defer func() { _ = body.Close() }()
	data, err := io.ReadAll(body)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": "artifact.read_failed"})
	}
	// Range support (single byte range).
	if rng := c.Get("Range"); strings.HasPrefix(rng, "bytes=") {
		parts := strings.SplitN(strings.TrimPrefix(rng, "bytes="), "-", 2)
		start, serr := strconv.Atoi(parts[0])
		if serr == nil && start >= 0 && start < len(data) {
			end := len(data) - 1
			if len(parts) == 2 && parts[1] != "" {
				if e, eerr := strconv.Atoi(parts[1]); eerr == nil && e >= start && e < len(data) {
					end = e
				}
			}
			c.Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
			return c.Status(http.StatusPartialContent).Send(data[start : end+1])
		}
	}
	return c.Send(data)
}

func f20ArtifactRevoke(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	if _, err := f20ScopedArtifact(c, deps, p); err != nil {
		return err
	}
	svc, _ := f20ArtifactService(deps)
	if _, err := svc.Revoke(c.Context(), c.Params("id"), p.ID, f20IsAdmin(p)); err != nil {
		return f20ArtifactErr(err)
	}
	return c.JSON(fiber.Map{"revoked": true})
}

func f20ArtifactPurge(c fiber.Ctx, deps F20Deps) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	if !f20IsAdmin(p) {
		return f20Err(http.StatusForbidden, "artifact.purge_admin_required")
	}
	if _, err := f20ScopedArtifact(c, deps, p); err != nil {
		return err
	}
	svc, _ := f20ArtifactService(deps)
	if _, err := svc.Purge(c.Context(), c.Params("id"), p.ID, true); err != nil {
		return f20ArtifactErr(err)
	}
	return c.JSON(fiber.Map{"purged": true})
}

// f20SpendChecker resolves F20Deps.SpendLimits, falling back to AEGIS_PG_DSN.
func f20SpendChecker(deps *F20Deps) (*spendlimit.Checker, error) {
	if deps.SpendLimits != nil {
		return deps.SpendLimits, nil
	}
	store, err := spendlimit.NewPostgresStoreFromEnv()
	if err != nil || store == nil {
		return nil, err
	}
	deps.SpendLimits = spendlimit.NewChecker(store, nil)
	return deps.SpendLimits, nil
}

func f20RequireSpendWorkspace(c fiber.Ctx, p auth.Principal, ledger audit.Ledger) (string, error) {
	ws := strings.TrimSpace(c.Params("id"))
	if ws == "" || !p.HasWorkspaceAccess(ws) {
		return "", f20Err(http.StatusNotFound, "workspace_not_found")
	}
	if !f20IsAdmin(p) {
		return "", f20Err(http.StatusForbidden, "spend_limit.admin_required")
	}
	c.Locals("audit.workspace_id", ws)
	_ = ledger
	return ws, nil
}

func f20SpendLimitsGet(c fiber.Ctx, deps F20Deps, ledger audit.Ledger) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	ws, err := f20RequireSpendWorkspace(c, p, ledger)
	if err != nil {
		return err
	}
	checker, err := f20SpendChecker(&deps)
	if err != nil {
		return f20Err(http.StatusServiceUnavailable, "spend_limits.unavailable")
	}
	if checker == nil || checker.Store == nil {
		return f20Err(http.StatusServiceUnavailable, "spend_limits.unavailable")
	}
	policy, err := checker.Store.GetPolicy(c.Context(), ws)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(fiber.Map{
		"workspace_id":      policy.WorkspaceID,
		"dept_id":           policy.DeptID,
		"shared_limit_usd":  policy.SharedLimitUSD,
		"default_limit_usd": policy.DefaultLimitUSD,
		"period":            policy.Period,
		"overrides":         policy.Overrides,
		"updated_by":        policy.UpdatedBy,
		"updated_at":        policy.UpdatedAt,
	})
}

func f20SpendLimitsPut(c fiber.Ctx, deps F20Deps, ledger audit.Ledger) error {
	p, err := f20Principal(c)
	if err != nil {
		return err
	}
	ws, err := f20RequireSpendWorkspace(c, p, ledger)
	if err != nil {
		return err
	}
	checker, err := f20SpendChecker(&deps)
	if err != nil || checker == nil || checker.Store == nil {
		return f20Err(http.StatusServiceUnavailable, "spend_limits.unavailable")
	}
	var req struct {
		DeptID          string                         `json:"dept_id"`
		SharedLimitUSD  *float64                       `json:"shared_limit_usd"`
		DefaultLimitUSD *float64                       `json:"default_limit_usd"`
		Period          string                         `json:"period"`
		Overrides       map[string]spendlimit.Override `json:"overrides"`
	}
	if len(c.Body()) == 0 || json.Unmarshal(c.Body(), &req) != nil {
		return f20Err(http.StatusBadRequest, "spend_limits.invalid_request")
	}
	current, err := checker.Store.GetPolicy(c.Context(), ws)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	policy := spendlimit.Policy{
		WorkspaceID:     ws,
		DeptID:          req.DeptID,
		SharedLimitUSD:  current.SharedLimitUSD,
		DefaultLimitUSD: current.DefaultLimitUSD,
		Period:          current.Period,
		Overrides:       current.Overrides,
	}
	if req.DeptID != "" {
		policy.DeptID = req.DeptID
	}
	if req.SharedLimitUSD != nil {
		policy.SharedLimitUSD = *req.SharedLimitUSD
	}
	if req.DefaultLimitUSD != nil {
		policy.DefaultLimitUSD = *req.DefaultLimitUSD
	}
	if req.Period != "" {
		policy.Period = req.Period
	}
	if req.Overrides != nil {
		policy.Overrides = req.Overrides
	}
	policy.Normalize()
	if err := policy.Validate(); err != nil {
		return f20Err(http.StatusBadRequest, "spend_limits.invalid_policy")
	}
	saved, err := checker.Store.PutPolicy(c.Context(), policy, p.ID)
	if err != nil {
		return f20Err(http.StatusBadRequest, "spend_limits.invalid_policy")
	}
	if ledger != nil {
		_, _ = ledger.Append(c.Context(), audit.Event{
			WorkspaceID: ws, PrincipalID: p.ID,
			Action: "spend_limit.updated", Outcome: "ok", TaskID: "ws:" + ws,
		})
	}
	return c.JSON(fiber.Map{
		"workspace_id":      saved.WorkspaceID,
		"dept_id":           saved.DeptID,
		"shared_limit_usd":  saved.SharedLimitUSD,
		"default_limit_usd": saved.DefaultLimitUSD,
		"period":            saved.Period,
		"overrides":         saved.Overrides,
		"updated_by":        saved.UpdatedBy,
		"updated_at":        saved.UpdatedAt,
	})
}

func f20ApprovalConflict(code, message string) error {
	return &DecisionAuthError{
		StatusCode: http.StatusConflict,
		Code:       code,
		Message:    message,
	}
}

// f20ValidateApprovalBinding enforces the F20-F3 binding between a
// factory.improvement approval and the proposal it was created for. It is
// fail-closed: a missing proposal, a mismatched approval id, wrong action/task
// risk/workspace/factory or a forged payload is rejected.
func f20ValidateApprovalBinding(ctx context.Context, deps F20Deps, a capability.Approval) (selfimprove.Proposal, error) {
	if a.Action != selfimprove.ActionImprovement {
		return selfimprove.Proposal{}, nil
	}
	if deps.SelfImproveStore == nil {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "improvement store unavailable")
	}
	proposalID, _ := a.Payload["proposal_id"].(string)
	if proposalID == "" {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "proposal_id missing from approval payload")
	}
	pv, err := deps.SelfImproveStore.GetProposal(ctx, proposalID)
	if err != nil {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "proposal not found")
	}
	if pv.ApprovalID == "" || pv.ApprovalID != a.ID {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "approval id does not match the proposal")
	}
	if a.TaskID != "imp:"+pv.ID {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "task id does not match the proposal")
	}
	if a.RiskClass != capability.RiskWriteShared {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "risk class must be write.shared")
	}
	if pv.WorkspaceID == "" || a.WorkspaceID != pv.WorkspaceID {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "workspace does not match the proposal")
	}
	if fid, ok := a.Payload["factory_id"].(string); ok && fid != "" && fid != pv.FactoryID {
		return selfimprove.Proposal{}, f20ApprovalConflict("approval_binding_invalid", "factory does not match the proposal")
	}
	return pv, nil
}

// F20ApprovalGuard enforces the approval binding and the reviewer pool guard
// BEFORE the F5 approval decision endpoint writes the decision. Returns a
// *DecisionAuthError (403 for agents/out-of-pool humans, 409 for a forged or
// stale binding). The reviewer pool is derived from the proposal's persisted
// reviewer_type, never from the approval payload (F20-F3).
func F20ApprovalGuard(ctx context.Context, deps F20Deps, p auth.Principal, a capability.Approval) error {
	if a.Action != selfimprove.ActionImprovement {
		return nil
	}
	if p.ID == "" || p.Kind == auth.KindAgent {
		return errAgentDecider()
	}
	pv, err := f20ValidateApprovalBinding(ctx, deps, a)
	if err != nil {
		return err
	}
	if a.State != capability.ApprovalPending {
		return f20ApprovalConflict("approval_not_pending", "approval is no longer pending")
	}
	if !a.ExpiresAt.IsZero() && !a.ExpiresAt.After(time.Now().UTC()) {
		return f20ApprovalConflict("approval_expired", "approval has expired")
	}
	if pv.Status != selfimprove.StatusProposed {
		return f20ApprovalConflict("approval_binding_invalid", "proposal is not awaiting review")
	}
	if deps.Reviewers == nil {
		// No member directory to build a pool from: whatever the reviewer type,
		// only an admin who belongs to the workspace may decide.
		if authz.HasAdminFlag(p) && p.HasWorkspaceAccess(pv.WorkspaceID) {
			return nil
		}
		return &DecisionAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "reviewer_not_eligible",
			Message:    "only a workspace admin may review this proposal",
		}
	}
	members, err := deps.Reviewers.ReviewerPool(ctx, pv.WorkspaceID, pv.ReviewerType, nil)
	if err != nil {
		return &DecisionAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "reviewer_not_eligible",
			Message:    "reviewer pool unavailable",
		}
	}
	if !selfimprove.IsEligibleDecider(p, pv.ReviewerType, nil, members) {
		return &DecisionAuthError{
			StatusCode: http.StatusForbidden,
			Code:       "reviewer_not_eligible",
			Message:    "principal is not in the improvement reviewer pool",
		}
	}
	return nil
}

// F20ApprovalDecisionHook propagates an approved/denied/expired capability.Approval
// to the improvement proposal after the F5 decision was persisted. It re-checks
// the approval<->proposal binding and returns an error on any mismatch so the
// decision route can fail closed (503) instead of only logging (F20-F3).
func F20ApprovalDecisionHook(ctx context.Context, deps F20Deps, a capability.Approval) error {
	if a.Action != selfimprove.ActionImprovement {
		return nil
	}
	if deps.SelfImprove == nil {
		return errors.New("self_improvement.engine_unavailable")
	}
	pv, err := f20ValidateApprovalBinding(ctx, deps, a)
	if err != nil {
		return err
	}
	_, err = deps.SelfImprove.HandleDecision(ctx, pv.ID, a)
	return err
}
