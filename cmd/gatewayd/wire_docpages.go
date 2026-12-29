package main

import (
	"context"
	"errors"

	"github.com/jackc/pgx/v5/pgxpool"

	gateway "github.com/aegis/aegis/cmd/gateway"
	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/docpages"
	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/aegis/aegis/internal/pages"
	"github.com/aegis/aegis/internal/router"
)

// registerDocPages mounts AG-12 workspace page-based knowledge routes and MCP tools.
func registerDocPages(app *gateway.App, pool *pgxpool.Pool, ledger audit.Ledger) {
	if app == nil || pool == nil {
		return
	}
	deps := router.DocPagesDeps{
		Store:  docpages.New(pool),
		Ledger: ledger,
	}
	router.RegisterDocPagesRoutes(app.API, deps)
	router.RegisterDocPagesMCPTools(app.MCPRegistry, deps)
}

// docpagesEvidenceResolver bridges AG-12 workspace docs into AG-19 GroundednessScorer
// strictly via local Postgres reads (zero HTTP requests / SSRF-proof).
type docpagesEvidenceResolver struct {
	store docpages.Store
}

func (r docpagesEvidenceResolver) ResolvePinnedPage(ctx context.Context, workspaceID string, cit eval.PageCitation) (eval.PinnedEvidenceDoc, error) {
	if r.store.Pages.DB == nil {
		return eval.PinnedEvidenceDoc{}, errors.New("docpages store unavailable")
	}
	st, err := r.store.VerifyCitation(ctx, workspaceID, docpages.Citation{
		Path:     cit.Path,
		Revision: cit.Revision,
		SHA256:   cit.SHA256,
	})
	if err != nil {
		return eval.PinnedEvidenceDoc{}, err
	}
	if st.Status != docpages.CitationValid {
		return eval.PinnedEvidenceDoc{
			Path:     cit.Path,
			Revision: cit.Revision,
			Stale:    true,
			Reason:   st.Reason,
		}, nil
	}
	rev, err := r.store.Read(ctx, workspaceID, cit.Path, cit.Revision)
	if errors.Is(err, pages.ErrNotFound) {
		return eval.PinnedEvidenceDoc{Path: cit.Path, Revision: cit.Revision, Stale: true, Reason: "page_not_found"}, nil
	}
	if err != nil {
		return eval.PinnedEvidenceDoc{}, err
	}
	return eval.PinnedEvidenceDoc{
		Path:     rev.Path,
		Revision: rev.Revision,
		SHA256:   rev.SHA256,
		Content:  rev.Content,
	}, nil
}
