// Package router - F15 Factory Definition as Code routes.
//
// Mounts the 7 /api/v1/factories... endpoints behind the same bearer + audit
// middlewares as every other /api/v1 route (R1, P0-C1: group middlewares are
// attached BEFORE any concrete route). Access control follows design §8, §8.1
// and §11: workspace-scoped reads (404 on no access), human-only mutations
// (403 agent_cannot_apply), read-only validate, immutable snapshots and CAS.
package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"testing/fstest"
	"time"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/authz"
	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/worker"
	"github.com/gofiber/fiber/v3"
	"github.com/jackc/pgx/v5"
)

const (
	factoryMaxBodyBytes  = 8 << 20 // 8 MiB tree + JSON envelope headroom
	factoryMaxFileBytes  = 1 << 20 // 1 MiB per file
	factoryMaxTreeBytes  = 8 << 20 // 8 MiB tree
	factoryMaxNameLength = 120
)

// FactoryStore is the persistence surface used by the F15 routes.
// *definition.PostgresStore satisfies it.
type FactoryStore interface {
	Snapshot(ctx context.Context, fdefID string) (definition.Snapshot, error)
	GetFactory(ctx context.Context, factoryID string) (definition.Factory, error)
	ListFactories(ctx context.Context, workspaceIDs []string, cursor string, limit int) ([]definition.Factory, string, error)
	ListDefinitions(ctx context.Context, factoryID, cursor string, limit int, includeFiles bool) ([]definition.Snapshot, string, error)
	CreateFactory(ctx context.Context, in definition.CreateFactoryInput) (definition.Factory, error)
	BeginTx(ctx context.Context) (pgx.Tx, error)
	CreateDefinition(ctx context.Context, tx pgx.Tx, snap definition.Snapshot, validatorVersion, message string) (definition.Snapshot, error)
	SetActiveDefinition(ctx context.Context, tx pgx.Tx, factoryID, fdefID, expectedActiveID string) error
	UpdateSyncState(ctx context.Context, factoryID string, update definition.SyncStateUpdate) error
}

// FactoryPauseStore is the optional F15-Δ1 kill-switch surface satisfied by
// *definition.PostgresStore without breaking existing FactoryStore fakes.
type FactoryPauseStore interface {
	SetPaused(ctx context.Context, factoryID string, paused bool, actorID, reason string) (definition.Factory, error)
}

// FactoryGitFetcher resolves and validates git-backed definitions (T9).
type FactoryGitFetcher interface {
	ValidateGit(ctx context.Context, req definition.GitDefinitionRequest) (*definition.GitDefinition, error)
	Sync(ctx context.Context, req definition.GitSyncRequest) definition.GitSyncResult
}

// FactoryAutomationMaterializer syncs F19 automations from an applied F15 snapshot.
type FactoryAutomationMaterializer interface {
	MaterializeSnapshot(ctx context.Context, snap definition.Snapshot) (int, error)
}

// FactoryAutomationMaterializerFunc adapts a function to FactoryAutomationMaterializer.
type FactoryAutomationMaterializerFunc func(ctx context.Context, snap definition.Snapshot) (int, error)

func (f FactoryAutomationMaterializerFunc) MaterializeSnapshot(ctx context.Context, snap definition.Snapshot) (int, error) {
	return f(ctx, snap)
}

// NewAutomationMaterializer wraps an automation.MaterializeStore for F15->F19 sync.
func NewAutomationMaterializer(store automation.MaterializeStore) FactoryAutomationMaterializer {
	if store == nil {
		return nil
	}
	return FactoryAutomationMaterializerFunc(func(ctx context.Context, snap definition.Snapshot) (int, error) {
		return automation.MaterializeSnapshot(ctx, store, snap)
	})
}

// RegisterFactoryRoutes mounts the 7 F15 endpoints on /api/v1.
// Passing nil store/git leaves the routes unmounted so gateways without the
// F15 backend keep their existing behavior.
func RegisterFactoryRoutes(g fiber.Router, ledger audit.Ledger, store FactoryStore, git FactoryGitFetcher) {
	RegisterFactoryRoutesWithMaterializer(g, ledger, store, git, nil)
}

// RegisterFactoryRoutesWithMaterializer mounts the 7 F15 endpoints on /api/v1
// and materializes F19 automations after an active definition snapshot commits.
func RegisterFactoryRoutesWithMaterializer(g fiber.Router, ledger audit.Ledger, store FactoryStore, git FactoryGitFetcher, materializer FactoryAutomationMaterializer) {
	if g == nil || store == nil {
		return
	}

	g.Get("/factories", authz.RequireScope(authz.ScopeFactoryRead), factoryHandler(func(c fiber.Ctx) error { return factoryList(c, store) }))
	g.Post("/factories", authz.RequireScope(authz.ScopeFactoryWrite), factoryHandler(func(c fiber.Ctx) error { return factoryCreate(c, ledger, store, git, materializer) }))
	g.Get("/factories/:id", authz.RequireScope(authz.ScopeFactoryRead), factoryHandler(func(c fiber.Ctx) error { return factoryGet(c, store) }))
	g.Get("/factories/:id/definitions", authz.RequireScope(authz.ScopeFactoryRead), factoryHandler(func(c fiber.Ctx) error { return factoryDefinitions(c, store) }))
	g.Post("/factories/:id/definitions/validate", authz.RequireScope(authz.ScopeFactoryRead), factoryHandler(func(c fiber.Ctx) error { return factoryValidate(c, store, git) }))
	g.Post("/factories/:id/definitions/apply", authz.RequireScope(authz.ScopeFactoryWrite), factoryHandler(func(c fiber.Ctx) error { return factoryApply(c, ledger, store, git, materializer) }))
	g.Post("/factories/:id/definitions/sync", authz.RequireScope(authz.ScopeFactoryWrite), factoryHandler(func(c fiber.Ctx) error { return factorySync(c, ledger, store, git, materializer) }))
	g.Post("/factories/:id/pause", authz.RequireScope(authz.ScopeFactoryWrite), factoryHandler(func(c fiber.Ctx) error { return factorySetPaused(c, ledger, store, true) }))
	g.Post("/factories/:id/resume", authz.RequireScope(authz.ScopeFactoryWrite), factoryHandler(func(c fiber.Ctx) error { return factorySetPaused(c, ledger, store, false) }))
}

func factoryMaterializeSnapshot(ctx context.Context, materializer FactoryAutomationMaterializer, snap definition.Snapshot) {
	if materializer == nil || snap.ID == "" {
		return
	}
	if _, err := materializer.MaterializeSnapshot(ctx, snap); err != nil {
		log.Printf("factory_routes: materialize automations for %s (%s): %v", snap.FactoryID, snap.ID, err)
	}
}

// factoryHTTPError carries the HTTP status + machine code from guards; the
// wrapper writes the JSON body once so returning a non-nil error never makes
// Fiber's ErrorHandler overwrite the response (QA/R17 finding).
type factoryHTTPError struct {
	status int
	code   string
}

func (e factoryHTTPError) Error() string { return e.code }

func factoryHandler(fn func(fiber.Ctx) error) fiber.Handler {
	return func(c fiber.Ctx) error {
		err := fn(c)
		var fe factoryHTTPError
		if errors.As(err, &fe) {
			return c.Status(fe.status).JSON(fiber.Map{"error": fe.code})
		}
		return err
	}
}

func factoryAuditWorkspace(c fiber.Ctx) error {
	if p, ok := auth.PrincipalFrom(c); ok && len(p.Workspaces) > 0 {
		c.Locals("audit.workspace_id", p.Workspaces[0])
	}
	return c.Next()
}

type factoryFileInput struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type factoryValidationResponse struct {
	OK               bool                    `json:"ok"`
	SHA256           string                  `json:"sha256,omitempty"`
	SchemaVersion    string                  `json:"schema_version,omitempty"`
	ValidatorVersion string                  `json:"validator_version,omitempty"`
	Summary          *definition.Summary     `json:"summary,omitempty"`
	Diagnostics      []definition.Diagnostic `json:"diagnostics"`
	Truncated        bool                    `json:"truncated"`
}

func validationResponse(res *definition.Result, diags []definition.Diagnostic) factoryValidationResponse {
	if res == nil {
		res = &definition.Result{}
	}
	if diags == nil {
		diags = res.Diagnostics
	}
	if diags == nil {
		diags = []definition.Diagnostic{}
	}
	out := factoryValidationResponse{
		OK:               res.OK,
		SHA256:           res.SHA256,
		SchemaVersion:    res.SchemaVersion,
		ValidatorVersion: res.ValidatorVersion,
		Diagnostics:      diags,
		Truncated:        res.Truncated,
	}
	if res.Summary.Name != "" || len(res.Summary.Workers) > 0 {
		s := res.Summary
		out.Summary = &s
	}
	return out
}

func factoryErr(_ fiber.Ctx, status int, code string) error {
	return factoryHTTPError{status: status, code: code}
}

func factoryPrincipal(c fiber.Ctx) (auth.Principal, error) {
	p, ok := auth.PrincipalFrom(c)
	if !ok {
		return auth.Principal{}, factoryErr(c, http.StatusUnauthorized, "unauthorized")
	}
	return p, nil
}

func factoryRequireHuman(c fiber.Ctx) (auth.Principal, error) {
	p, err := factoryPrincipal(c)
	if err != nil {
		return auth.Principal{}, err
	}
	if p.Kind != auth.KindHuman {
		return auth.Principal{}, factoryErr(c, http.StatusForbidden, "agent_cannot_apply")
	}
	return p, nil
}

func factoryLoad(c fiber.Ctx, store FactoryStore, id string, p auth.Principal) (definition.Factory, error) {
	if !definition.IsValidFactoryID(id) {
		return definition.Factory{}, factoryErr(c, http.StatusNotFound, "factory_not_found")
	}
	f, err := store.GetFactory(c.Context(), id)
	if err != nil || !p.HasWorkspaceAccess(f.WorkspaceID) {
		// Never reveal whether a factory in another workspace exists (§8).
		return definition.Factory{}, factoryErr(c, http.StatusNotFound, "factory_not_found")
	}
	c.Locals("audit.workspace_id", f.WorkspaceID)
	return f, nil
}

func factorySnapshotForFactory(ctx context.Context, store FactoryStore, factoryID, fdefID string) (definition.Snapshot, error) {
	if !definition.IsValidDefinitionID(fdefID) {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	s, err := store.Snapshot(ctx, fdefID)
	if err != nil {
		return definition.Snapshot{}, err
	}
	if s.ID != fdefID || s.FactoryID != factoryID {
		return definition.Snapshot{}, definition.ErrNotFound
	}
	return s, nil
}

func isLowerHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func factoryDeclaredAlias(files []definition.File) string {
	tree, _ := definition.Parse(files)
	if tree == nil || tree.Factory.XAegis == nil {
		return ""
	}
	alias, _ := tree.Factory.XAegis["alias"].(string)
	return alias
}

func factoryReadBody(c fiber.Ctx) ([]byte, error) {
	b := c.Body()
	if len(b) > factoryMaxBodyBytes {
		return nil, factoryErr(c, http.StatusRequestEntityTooLarge, "definition_too_large")
	}
	return b, nil
}

func factoryDecode(c fiber.Ctx, dst any) error {
	b, err := factoryReadBody(c)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(b, dst); err != nil {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
	return nil
}

func factoryValidateFiles(files []factoryFileInput) ([]definition.File, int) {
	if len(files) > 4096 {
		return nil, http.StatusRequestEntityTooLarge
	}
	out := make([]definition.File, 0, len(files))
	var total int64
	for _, f := range files {
		if len(f.Path) == 0 {
			return nil, http.StatusBadRequest
		}
		if len(f.Content) > factoryMaxFileBytes {
			return nil, http.StatusRequestEntityTooLarge
		}
		total += int64(len(f.Content))
		if total > factoryMaxTreeBytes {
			return nil, http.StatusRequestEntityTooLarge
		}
		out = append(out, definition.File{Path: f.Path, Content: f.Content})
	}
	return out, 0
}

func factoryMapFS(files []definition.File) fstest.MapFS {
	m := make(fstest.MapFS, len(files))
	for _, f := range files {
		m[f.Path] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	return m
}

func factorySizeCode(status int) string {
	if status == http.StatusBadRequest {
		return "bad_request"
	}
	return "definition_too_large"
}

func factoryValidateDefinition(files []definition.File, opts definition.Options) (*definition.Result, []definition.File, []definition.Diagnostic) {
	tree, parseDiags := definition.Parse(files)
	if len(parseDiags) > 0 && hasErrorDiagnostics(parseDiags) {
		res := &definition.Result{
			ValidatorVersion: definition.ValidatorVersion,
			Diagnostics:      parseDiags,
			Truncated:        len(parseDiags) >= opts.MaxErrors,
		}
		return res, nil, parseDiags
	}
	var canonical []definition.File
	if tree != nil {
		canonical = tree.Files
	}
	res, diags := definition.Validate(factoryMapFS(files), opts)
	return res, canonical, diags
}

func hasErrorDiagnostics(diags []definition.Diagnostic) bool {
	for _, d := range diags {
		if d.Severity == "error" {
			return true
		}
	}
	return false
}

func factoryOptions() definition.Options {
	return definition.Options{}
}

func factoryDTO(f definition.Factory) fiber.Map {
	return fiber.Map{
		"id": f.ID, "workspace_id": f.WorkspaceID, "name": f.Name,
		"alias": f.Alias, "description": f.Description, "source": f.Source,
		"sync_mode":    f.SyncMode,
		"git":          nilIfEmptyGit(f),
		"active":       nil,
		"last_sync_at": f.LastSyncAt, "last_sync_commit": f.LastSyncCommit,
		"last_sync_error": f.LastSyncError,
		"paused":          f.Paused,
		"paused_at":       f.PausedAt,
		"paused_by":       f.PausedBy,
		"pause_reason":    f.PauseReason,
		"created_by":      f.CreatedBy, "created_at": f.CreatedAt, "updated_at": f.UpdatedAt,
	}
}

func nilIfEmptyGit(f definition.Factory) any {
	if f.GitRepo == "" {
		return nil
	}
	return fiber.Map{"repo": f.GitRepo, "ref": f.GitRef, "path": f.GitPath}
}

func snapshotDTO(s definition.Snapshot, activeID string, includeSummary bool, includeFiles bool) fiber.Map {
	d := fiber.Map{
		"id": s.ID, "factory_id": s.FactoryID, "seq": s.Seq, "sha256": s.SHA256,
		"schema_version": s.SchemaVersion, "origin": s.Origin,
		"git_commit": s.GitCommit, "git_ref": s.GitRef,
		"parent_definition_id": s.ParentID, "applied_by": s.AppliedBy,
		"applied_at": s.AppliedAt, "validator_version": s.ValidatorVersion,
		"message": s.Message, "active": s.ID == activeID,
	}
	if includeSummary {
		d["summary"] = s.Summary
	}
	if includeFiles {
		d["files"] = s.Files
	}
	return d
}

func factoryAppendAudit(ledger audit.Ledger, ctx context.Context, p auth.Principal, workspaceID, factoryID, action, definitionID string) {
	if ledger == nil {
		return
	}
	_, _ = ledger.Append(ctx, audit.Event{
		OccurredAt:  time.Now().UTC(),
		WorkspaceID: workspaceID,
		TaskID:      "fac:" + factoryID,
		Principal:   p,
		PrincipalID: p.ID,
		Action:      action,
		Command:     definitionID,
		Outcome:     "ok",
	})
}

func factoryList(c fiber.Ctx, store FactoryStore) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	workspaces := append([]string{}, p.Workspaces...)
	if ws := strings.TrimSpace(c.Query("workspace_id")); ws != "" {
		allowed := false
		for _, w := range workspaces {
			if w == ws {
				allowed = true
				break
			}
		}
		if !allowed {
			return factoryErr(c, http.StatusNotFound, "factory_not_found")
		}
		workspaces = []string{ws}
	}
	if len(workspaces) == 0 {
		return c.JSON(fiber.Map{"items": []any{}})
	}
	limit := clampFactoryLimit(c.Query("limit"))
	items, next, err := store.ListFactories(c.Context(), workspaces, c.Query("cursor"), limit)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	out := make([]fiber.Map, 0, len(items))
	for _, f := range items {
		if DefaultPolicyEngine != nil {
			if dec := DefaultPolicyEngine.CheckResource(p, f.WorkspaceID, "factory", f.ID, "read"); !dec.Allowed {
				continue
			}
		}
		d := factoryDTO(f)
		if f.DefinitionID != "" {
			if snap, serr := factorySnapshotForFactory(c.Context(), store, f.ID, f.DefinitionID); serr == nil {
				d["active"] = fiber.Map{
					"definition_id": snap.ID, "seq": snap.Seq, "sha256": snap.SHA256,
					"schema_version": snap.SchemaVersion, "origin": snap.Origin,
					"git_commit": snap.GitCommit, "applied_at": snap.AppliedAt, "applied_by": snap.AppliedBy,
				}
			}
		}
		out = append(out, d)
	}
	resp := fiber.Map{"items": out}
	if next != "" {
		resp["next_cursor"] = next
	}
	return c.JSON(resp)
}

func clampFactoryLimit(raw string) int {
	var n int
	_, err := fmt.Sscanf(raw, "%d", &n)
	if err != nil || n <= 0 {
		return 20
	}
	if n > 100 {
		return 100
	}
	return n
}

func factoryGet(c fiber.Ctx, store FactoryStore) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	d := factoryDTO(f)
	if f.DefinitionID != "" {
		if snap, serr := factorySnapshotForFactory(c.Context(), store, f.ID, f.DefinitionID); serr == nil {
			d["active"] = snapshotDTO(snap, f.DefinitionID, true, false)
		}
	}
	return c.JSON(d)
}

func factoryDefinitions(c fiber.Ctx, store FactoryStore) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	include := c.Query("include")
	includeFiles := include == "files"
	includeSummary := include == "summary" || includeFiles || include == ""
	items, next, err := store.ListDefinitions(c.Context(), f.ID, c.Query("cursor"), clampFactoryLimit(c.Query("limit")), includeFiles)
	if err != nil {
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	if defID := c.Query("definition_id"); defID != "" {
		one, serr := factorySnapshotForFactory(c.Context(), store, f.ID, defID)
		if serr != nil {
			return factoryErr(c, http.StatusNotFound, "definition_not_found")
		}
		items = []definition.Snapshot{one}
		next = ""
	}
	out := make([]fiber.Map, 0, len(items))
	for _, s := range items {
		out = append(out, snapshotDTO(s, f.DefinitionID, includeSummary, includeFiles))
	}
	resp := fiber.Map{"items": out}
	if next != "" {
		resp["next_cursor"] = next
	}
	return c.JSON(resp)
}

func factoryCreate(c fiber.Ctx, ledger audit.Ledger, store FactoryStore, git FactoryGitFetcher, materializer FactoryAutomationMaterializer) error {
	p, err := factoryRequireHuman(c)
	if err != nil {
		return err
	}
	var req struct {
		WorkspaceID string `json:"workspace_id"`
		Name        string `json:"name"`
		Alias       string `json:"alias"`
		Description string `json:"description"`
		Source      string `json:"source"`
		SyncMode    string `json:"sync_mode"`
		Git         *struct {
			Repo string `json:"repo"`
			Ref  string `json:"ref"`
			Path string `json:"path"`
		} `json:"git"`
		Definition *struct {
			Files []factoryFileInput `json:"files"`
		} `json:"definition"`
		// Template and Repository start from a shipped template instead of
		// Definition.
		Template   string `json:"template"`
		Repository string `json:"repository"`
	}
	if err := factoryDecode(c, &req); err != nil {
		return err
	}
	if req.WorkspaceID == "" || req.Name == "" || req.Alias == "" || len(req.Name) > factoryMaxNameLength {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
	if !p.HasWorkspaceAccess(req.WorkspaceID) {
		return factoryErr(c, http.StatusNotFound, "factory_not_found")
	}
	if req.Source != "managed" && req.Source != "git" {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
	if req.SyncMode == "" {
		req.SyncMode = "manual"
	}
	if req.Source == "git" {
		if req.Git == nil || req.Git.Repo == "" {
			return factoryErr(c, http.StatusBadRequest, "bad_request")
		}
		if err := definition.ValidateGitRepo(req.Git.Repo); err != nil {
			return factoryErr(c, http.StatusBadRequest, "git_repo_invalid")
		}
		if req.Git.Ref != "" {
			if err := definition.ValidateGitRef(req.Git.Ref); err != nil {
				return factoryErr(c, http.StatusBadRequest, "bad_request")
			}
		}
		if req.Git.Path != "" {
			if err := definition.ValidateGitPath(req.Git.Path); err != nil {
				return factoryErr(c, http.StatusBadRequest, "bad_request")
			}
		}
		if req.SyncMode != "manual" && req.SyncMode != "on_merge" {
			return factoryErr(c, http.StatusBadRequest, "bad_request")
		}
	} else if req.SyncMode != "manual" {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}

	if req.Template != "" {
		if req.Definition != nil || req.Source != "managed" {
			return factoryErr(c, http.StatusBadRequest, "bad_request")
		}
		files, err := factoryTemplateFiles(req.Template, req.Repository)
		if err != nil {
			return err
		}
		req.Definition = &struct {
			Files []factoryFileInput `json:"files"`
		}{Files: files}
	}

	// Validate attached definition BEFORE creating the factory (atomic on invalid).
	var validated *definition.Result
	var canonical []definition.File
	if req.Definition != nil {
		files, status := factoryValidateFiles(req.Definition.Files)
		if status != 0 {
			return factoryErr(c, status, factorySizeCode(status))
		}
		opts := factoryOptions()
		opts.WorkspaceID = req.WorkspaceID
		validated, canonical, _ = factoryValidateDefinition(files, opts)
		if !validated.OK {
			return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{
				"error": "definition_invalid", "validation": validationResponse(validated, nil),
			})
		}
		if alias := factoryDeclaredAlias(canonical); alias != "" && alias != req.Alias {
			return factoryErr(c, http.StatusConflict, "factory_alias_immutable")
		}
	}

	in := definition.CreateFactoryInput{
		WorkspaceID: req.WorkspaceID, Name: req.Name, Alias: req.Alias,
		Description: req.Description, Source: req.Source, SyncMode: req.SyncMode,
		CreatedBy: p.ID,
	}
	if req.Source == "git" {
		in.GitRepo = req.Git.Repo
		in.GitRef = orDefaultString(req.Git.Ref, "main")
		in.GitPath = req.Git.Path
	}

	var f definition.Factory
	// Atomic create+apply when the store supports transactional creation.
	if txCreator, ok := store.(interface {
		CreateFactoryTx(context.Context, pgx.Tx, definition.CreateFactoryInput) (definition.Factory, error)
	}); ok && validated != nil && validated.OK {
		tx, txErr := store.BeginTx(c.Context())
		if txErr != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": txErr.Error()})
		}
		defer func() { _ = tx.Rollback(c.Context()) }()
		f, err = txCreator.CreateFactoryTx(c.Context(), tx, in)
		if err != nil {
			return factoryCreateError(c, err)
		}
		snap := definition.Snapshot{
			FactoryID: f.ID, WorkspaceID: f.WorkspaceID, SHA256: validated.SHA256,
			SchemaVersion: validated.SchemaVersion, Origin: "managed",
			AppliedBy: p.ID, AppliedAt: time.Now().UTC(), Files: canonical, Summary: validated.Summary,
		}
		created, err := store.CreateDefinition(c.Context(), tx, snap, definition.ValidatorVersion, "")
		if err != nil {
			return factoryCreateError(c, err)
		}
		if err := store.SetActiveDefinition(c.Context(), tx, f.ID, created.ID, ""); err != nil {
			return factoryCreateError(c, err)
		}
		if err := tx.Commit(c.Context()); err != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
		}
		created.ValidatorVersion = definition.ValidatorVersion
		if created.FactoryID == "" {
			created.FactoryID = f.ID
		}
		if created.WorkspaceID == "" {
			created.WorkspaceID = f.WorkspaceID
		}
		if created.AppliedBy == "" {
			created.AppliedBy = p.ID
		}
		if len(created.Files) == 0 && len(canonical) > 0 {
			created.Files = canonical
		}
		f.DefinitionID = created.ID
		factoryMaterializeSnapshot(c.Context(), materializer, created)
		factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.created", created.ID)
		return c.Status(http.StatusCreated).JSON(fiber.Map{"factory": factoryDTO(f), "active": snapshotDTO(created, created.ID, true, false)})
	}

	f, err = store.CreateFactory(c.Context(), in)
	if err != nil {
		return factoryCreateError(c, err)
	}
	if validated != nil && validated.OK {
		snap, applyErr := factoryApplySnapshot(c.Context(), store, f, canonical, validated, "managed", "", "", "", "", p.ID, "")
		if applyErr != nil {
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": applyErr.Error()})
		}
		f.DefinitionID = snap.ID
		factoryMaterializeSnapshot(c.Context(), materializer, snap)
	}
	factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.created", f.DefinitionID)
	return c.Status(http.StatusCreated).JSON(fiber.Map{"factory": factoryDTO(f)})
}

func factoryCreateError(c fiber.Ctx, err error) error {
	if errors.Is(err, definition.ErrAliasExists) {
		return factoryErr(c, http.StatusConflict, "factory_alias_exists")
	}
	if errors.Is(err, definition.ErrInvalidInput) || errors.Is(err, definition.ErrWorkspaceMismatch) {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
	return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
}

func orDefaultString(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func factoryValidate(c fiber.Ctx, store FactoryStore, git FactoryGitFetcher) error {
	p, err := factoryPrincipal(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	var req struct {
		Source  string              `json:"source"`
		Files   []factoryFileInput  `json:"files"`
		Ref     string              `json:"ref"`
		Commit  string              `json:"commit"`
		Options *definition.Options `json:"options"`
	}
	if err := factoryDecode(c, &req); err != nil {
		return err
	}
	opts := factoryOptions()
	if req.Options != nil && req.Options.MaxErrors > 0 && req.Options.MaxErrors <= 1000 {
		opts.MaxErrors = req.Options.MaxErrors
	}
	opts.WorkspaceID = f.WorkspaceID

	switch req.Source {
	case "files":
		files, status := factoryValidateFiles(req.Files)
		if status != 0 {
			return factoryErr(c, status, factorySizeCode(status))
		}
		res, _, _ := factoryValidateDefinition(files, opts)
		return c.JSON(validationResponse(res, nil))
	case "git":
		if f.Source != "git" || git == nil {
			return factoryErr(c, http.StatusConflict, "not_git_backed")
		}
		ref := orDefaultString(req.Ref, f.GitRef)
		g, gerr := git.ValidateGit(c.Context(), definition.GitDefinitionRequest{
			ExpectedRepo: f.GitRepo, Repo: f.GitRepo, GitRef: f.GitRef,
			GitPath: f.GitPath, Ref: ref, Commit: req.Commit, Options: opts,
		})
		if gerr != nil {
			return factoryGitErrorResponse(c, gerr)
		}
		resp := validationResponse(g.Result, g.Diagnostics)
		if g.Result != nil {
			resp.OK = g.Result.OK
		} else {
			resp.OK = !hasErrorDiagnostics(g.Diagnostics)
		}
		return c.JSON(resp)
	default:
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
}

func factoryGitErrorResponse(c fiber.Ctx, err error) error {
	var ge *definition.GitError
	if errors.As(err, &ge) {
		status := ge.HTTPStatus
		if status == 0 {
			status = http.StatusBadGateway
		}
		return c.Status(status).JSON(fiber.Map{"error": ge.Code})
	}
	return c.Status(http.StatusBadGateway).JSON(fiber.Map{"error": "git_upstream_error"})
}

func factoryApply(c fiber.Ctx, ledger audit.Ledger, store FactoryStore, git FactoryGitFetcher, materializer FactoryAutomationMaterializer) error {
	p, err := factoryRequireHuman(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	var req struct {
		Source           string             `json:"source"`
		Files            []factoryFileInput `json:"files"`
		Commit           string             `json:"commit"`
		RollbackTo       string             `json:"rollback_to"`
		Message          string             `json:"message"`
		ExpectedActiveID string             `json:"expected_active_id"`
	}
	if err := factoryDecode(c, &req); err != nil {
		return err
	}
	origin := req.Source
	if origin != "managed" && origin != "git" && origin != "rollback" {
		return factoryErr(c, http.StatusBadRequest, "bad_request")
	}
	if origin != f.Source && origin != "rollback" {
		return factoryErr(c, http.StatusUnprocessableEntity, "source_mismatch")
	}

	opts := factoryOptions()
	opts.WorkspaceID = f.WorkspaceID
	active, _ := factorySnapshotForFactory(c.Context(), store, f.ID, f.DefinitionID)

	files := []definition.File{}
	var res *definition.Result
	gitCommit, gitRef, parentID := "", "", ""
	sha256 := ""

	switch origin {
	case "managed":
		parsed, status := factoryValidateFiles(req.Files)
		if status != 0 {
			return factoryErr(c, status, factorySizeCode(status))
		}
		res, files, _ = factoryValidateDefinition(parsed, opts)
		if !res.OK {
			return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{
				"error": "definition_invalid", "validation": validationResponse(res, nil),
			})
		}
		sha256 = res.SHA256
		if alias := factoryDeclaredAlias(files); alias != "" && alias != f.Alias {
			return factoryErr(c, http.StatusConflict, "factory_alias_immutable")
		}
	case "git":
		if f.Source != "git" || git == nil {
			return factoryErr(c, http.StatusConflict, "not_git_backed")
		}
		if !isLowerHex40(req.Commit) {
			return factoryErr(c, http.StatusBadRequest, "bad_request")
		}
		g, gerr := git.ValidateGit(c.Context(), definition.GitDefinitionRequest{
			ExpectedRepo: f.GitRepo, Repo: f.GitRepo, GitRef: f.GitRef,
			GitPath: f.GitPath, Commit: req.Commit, Options: opts,
		})
		if gerr != nil {
			return factoryGitErrorResponse(c, gerr)
		}
		files = g.Files
		res = g.Result
		gitCommit, gitRef = g.Commit, f.GitRef
		if res == nil {
			res = &definition.Result{OK: !hasErrorDiagnostics(g.Diagnostics), Diagnostics: g.Diagnostics, ValidatorVersion: definition.ValidatorVersion}
		}
		if !res.OK {
			return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{
				"error": "definition_invalid", "validation": validationResponse(res, g.Diagnostics),
			})
		}
		sha256 = res.SHA256
		if alias := factoryDeclaredAlias(files); alias != "" && alias != f.Alias {
			return factoryErr(c, http.StatusConflict, "factory_alias_immutable")
		}
	case "rollback":
		if !definition.IsValidDefinitionID(req.RollbackTo) {
			return factoryErr(c, http.StatusNotFound, "definition_not_found")
		}
		target, terr := factorySnapshotForFactory(c.Context(), store, f.ID, req.RollbackTo)
		if terr != nil || target.FactoryID != f.ID {
			return factoryErr(c, http.StatusNotFound, "definition_not_found")
		}
		files = target.Files
		res = &definition.Result{
			OK: true, SHA256: target.SHA256, SchemaVersion: target.SchemaVersion,
			ValidatorVersion: definition.ValidatorVersion, Summary: target.Summary,
		}
		sha256 = target.SHA256
		// store rejects git_commit for origin=rollback (§7 CHECK); keep git_ref only.
		gitRef, parentID = target.GitRef, target.ID
		origin = "rollback"
	}

	if active.ID != "" && active.SHA256 == sha256 && (req.ExpectedActiveID == "" || req.ExpectedActiveID == active.ID) {
		return c.JSON(fiber.Map{"applied": false, "definition_id": active.ID, "sha256": sha256})
	}
	snap, err := factoryApplySnapshot(c.Context(), store, f, files, res, origin, gitCommit, gitRef, parentID, req.ExpectedActiveID, p.ID, req.Message)
	if err != nil {
		if errors.Is(err, definition.ErrConflict) {
			return factoryErr(c, http.StatusConflict, "active_definition_changed")
		}
		if errors.Is(err, definition.ErrAliasExists) {
			return factoryErr(c, http.StatusConflict, "factory_alias_exists")
		}
		return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": err.Error()})
	}
	action := "factory.definition.applied"
	if origin == "rollback" {
		action = "factory.definition.rolled_back"
	}
	factoryMaterializeSnapshot(c.Context(), materializer, snap)
	factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, action, snap.ID)
	lostSkills := []string{}
	if active.ID != "" {
		lostSkills = worker.DetectLostSkills(collectSnapshotSkillPaths(active.Files), collectSnapshotSkillPaths(snap.Files))
		if len(lostSkills) == 0 {
			lostSkills = []string{}
		}
	}
	return c.Status(http.StatusCreated).JSON(fiber.Map{
		"definition_id": snap.ID, "seq": snap.Seq, "sha256": snap.SHA256,
		"applied": true, "active": true, "warnings": factoryWarnings(res),
		"lost_skills": lostSkills,
	})
}

func collectSnapshotSkillPaths(files []definition.File) []string {
	out := make([]string, 0)
	for _, f := range files {
		p := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(f.Path), "\\", "/"), "./")
		if strings.HasSuffix(p, "/SKILL.md") || strings.Contains(p, "/skills/") || strings.HasPrefix(p, "skills/") {
			out = append(out, p)
		}
	}
	return out
}

func factoryWarnings(res *definition.Result) []definition.Diagnostic {
	out := []definition.Diagnostic{}
	if res == nil {
		return out
	}
	for _, d := range res.Diagnostics {
		if d.Severity == "warning" {
			out = append(out, d)
		}
	}
	return out
}

func factoryApplySnapshot(ctx context.Context, store FactoryStore, f definition.Factory, files []definition.File, res *definition.Result, origin, gitCommit, gitRef, parentID, expectedActiveID, appliedBy, message string) (definition.Snapshot, error) {
	tx, err := store.BeginTx(ctx)
	if err != nil {
		return definition.Snapshot{}, err
	}
	defer func() { _ = tx.Rollback(ctx) }()

	snap := definition.Snapshot{
		FactoryID: f.ID, WorkspaceID: f.WorkspaceID, SHA256: res.SHA256,
		SchemaVersion: res.SchemaVersion, Origin: origin, GitCommit: gitCommit,
		GitRef: gitRef, ParentID: parentID, AppliedBy: appliedBy, AppliedAt: time.Now().UTC(),
		Files: files, Summary: res.Summary,
	}
	created, err := store.CreateDefinition(ctx, tx, snap, definition.ValidatorVersion, message)
	if err != nil {
		return definition.Snapshot{}, err
	}
	if err := store.SetActiveDefinition(ctx, tx, f.ID, created.ID, expectedActiveID); err != nil {
		return definition.Snapshot{}, err
	}
	if err := tx.Commit(ctx); err != nil {
		return definition.Snapshot{}, err
	}
	created.ValidatorVersion = definition.ValidatorVersion
	created.Message = message
	if created.FactoryID == "" {
		created.FactoryID = f.ID
	}
	if created.WorkspaceID == "" {
		created.WorkspaceID = f.WorkspaceID
	}
	if created.AppliedBy == "" {
		created.AppliedBy = appliedBy
	}
	if len(created.Files) == 0 && len(files) > 0 {
		created.Files = files
	}
	return created, nil
}

func factorySync(c fiber.Ctx, ledger audit.Ledger, store FactoryStore, git FactoryGitFetcher, materializer FactoryAutomationMaterializer) error {
	p, err := factoryRequireHuman(c)
	if err != nil {
		return err
	}
	f, err := factoryLoad(c, store, c.Params("id"), p)
	if err != nil {
		return err
	}
	if f.Source != "git" || git == nil {
		return factoryErr(c, http.StatusConflict, "not_git_backed")
	}
	var req struct {
		Ref              string `json:"ref"`
		ExpectedActiveID string `json:"expected_active_id"`
	}
	if err := factoryDecode(c, &req); err != nil {
		return err
	}
	ref := orDefaultString(req.Ref, f.GitRef)
	active, _ := factorySnapshotForFactory(c.Context(), store, f.ID, f.DefinitionID)
	opts := factoryOptions()
	opts.WorkspaceID = f.WorkspaceID
	res := git.Sync(c.Context(), definition.GitSyncRequest{
		ExpectedRepo: f.GitRepo, Repo: f.GitRepo, GitRef: f.GitRef, GitPath: f.GitPath,
		Ref: ref, ActiveCommit: active.GitCommit, Options: opts,
	})
	if res.Status == definition.GitSyncUpstreamError {
		_ = store.UpdateSyncState(c.Context(), f.ID, definition.SyncStateUpdate{LastSyncAt: time.Now().UTC(), LastSyncError: res.Err.Error()})
		factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.definition.sync_failed", "")
		return factoryGitErrorResponse(c, res.Err)
	}
	if res.Status == definition.GitSyncInvalid {
		_ = store.UpdateSyncState(c.Context(), f.ID, definition.SyncStateUpdate{LastSyncAt: time.Now().UTC(), LastSyncCommit: res.Commit, LastSyncError: "definition_invalid"})
		factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.definition.sync_failed", "")
		validation := validationResponse(res.Validation, res.Diagnostics)
		validation.OK = false
		return c.Status(http.StatusUnprocessableEntity).JSON(fiber.Map{"error": "definition_invalid", "validation": validation})
	}
	if res.Status == definition.GitSyncUnchanged {
		_ = store.UpdateSyncState(c.Context(), f.ID, definition.SyncStateUpdate{LastSyncAt: time.Now().UTC(), LastSyncCommit: res.Commit})
		return c.JSON(fiber.Map{"changed": false, "commit": res.Commit})
	}
	// changed
	validation := res.Validation
	if validation == nil {
		validation = &definition.Result{OK: !hasErrorDiagnostics(res.Diagnostics), Diagnostics: res.Diagnostics}
	}
	if f.SyncMode == "on_merge" {
		snap, aerr := factoryApplySnapshot(c.Context(), store, f, res.Files, validation, "git", res.Commit, ref, "", req.ExpectedActiveID, p.ID, "")
		if aerr != nil {
			if errors.Is(aerr, definition.ErrConflict) {
				return factoryErr(c, http.StatusConflict, "active_definition_changed")
			}
			return c.Status(http.StatusInternalServerError).JSON(fiber.Map{"error": aerr.Error()})
		}
		_ = store.UpdateSyncState(c.Context(), f.ID, definition.SyncStateUpdate{LastSyncAt: time.Now().UTC(), LastSyncCommit: res.Commit})
		factoryMaterializeSnapshot(c.Context(), materializer, snap)
		factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.definition.applied", snap.ID)
		return c.JSON(fiber.Map{"changed": true, "applied": true, "definition_id": snap.ID, "seq": snap.Seq, "sha256": snap.SHA256, "commit": res.Commit})
	}
	// manual: candidate is NOT written to DB (§8).
	_ = store.UpdateSyncState(c.Context(), f.ID, definition.SyncStateUpdate{LastSyncAt: time.Now().UTC(), LastSyncCommit: res.Commit, LastSyncError: ""})
	factoryAppendAudit(ledger, c.Context(), p, f.WorkspaceID, f.ID, "factory.definition.sync_candidate", res.Commit)
	return c.JSON(fiber.Map{
		"changed": true, "applied": false, "commit": res.Commit,
		"sha256": validation.SHA256, "validation": validationResponse(validation, res.Diagnostics),
	})
}
