package intake

import (
	"context"
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/aegis/aegis/internal/factory/definition"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

func TestWithoutAPolicyFindingsWaitForAPerson(t *testing.T) {
	in, st, c := setup(api{})
	st.settings.Acceptance = &publish.Acceptance{}
	st.open = st.settings.MaxOpenPRs // what only waits needs no pull request
	quote := "return 5"
	output := map[string]any{
		"outputs": map[string]any{"findings": []any{map[string]any{"title": "x", "body": "x", "files": []any{"a.go"}, "stage": "fix",
			"evidence": []any{map[string]any{"path": "a.go", "quote": quote}}}}},
		"_evidence": map[string]any{"commit": head, "files": []any{"a.go"}, "checks": []any{map[string]any{"id": workitem.QuoteID("a.go", quote), "path": "a.go", "line": 1, "sha256": strings.Repeat("c", 64)}}},
	}
	got, err := in.Findings(t.Context(), st.f, workitem.WorkItem{ID: "wi_scan"}, output, []string{"fix"})
	if err != nil || len(got) != 1 || got[0].ProposalID == "" || got[0].Waiting != publish.WaitPolicyOff || len(c.got) != 0 {
		t.Fatalf("err = %v, outcomes = %+v, items = %v", err, got, c.got)
	}
}

func TestRiskOfFollowsTheRiskSorter(t *testing.T) {
	raw, err := os.ReadFile("../../../factory/risk.py")
	if err != nil {
		t.Fatal(err)
	}
	block := func(name string) string {
		_, rest, _ := strings.Cut(string(raw), name+" = (\n")
		b, _, _ := strings.Cut(rest, "\n)\n")
		return b
	}
	var patterns, exts []string
	for _, m := range regexp.MustCompile(`re\.compile\(r"([^"]+)"`).FindAllStringSubmatch(block("SENSITIVE_PATH_PATTERNS"), -1) {
		patterns = append(patterns, m[1])
	}
	for _, m := range regexp.MustCompile(`"([^"]+)"`).FindAllStringSubmatch(block("LOW_RISK_EXTENSIONS"), -1) {
		exts = append(exts, m[1])
	}
	if want := "(?i)" + strings.Join(patterns, "|"); len(patterns) == 0 || sensitivePath.String() != want {
		t.Errorf("sensitive paths = %s\nfactory/risk.py has %s", sensitivePath, want)
	}
	if !slices.Equal(exts, harmlessExt) {
		t.Errorf("harmless = %v, factory/risk.py has %v", harmlessExt, exts)
	}
	for files, want := range map[string]string{"a.md": "low", "a.md b.go": "medium", "a.md internal/auth/x.md": "high"} {
		if got := riskOf(strings.Fields(files)); got != want {
			t.Errorf("%s: %s, want %s", files, got, want)
		}
	}
}

const proposalFactory = `schemaVersion: "0.2.0"
name: proposals
repositories:
  - owner: acme
    name: app
workerDefaults:
  model: demo-model
blueprint:
  worker: foreman
  start:
    to: fix
  stages:
    fix:
      worker: impl
      prompt: Fix it.
      to: end
`

type oneFactory struct {
	*workitem.PostgresStore
	snap definition.Snapshot
	pool *pgxpool.Pool
}

func (s oneFactory) Snapshot(context.Context, string) (definition.Snapshot, error) { return s.snap, nil }
func (s oneFactory) GetFactory(ctx context.Context, _ string) (definition.Factory, error) {
	// The real store reads this outside the transaction of the caller.
	return definition.Factory{ID: s.snap.FactoryID, WorkspaceID: s.snap.WorkspaceID, DefinitionID: s.snap.ID}, s.pool.Ping(ctx)
}

// gateway is one gateway with its own connections. Its items cost 1 USD at most.
type gateway struct {
	PostgresStore
	*workitem.Service
}

func (g gateway) Create(ctx context.Context, in workitem.CreateInput) (workitem.WorkItem, bool, error) {
	in.BudgetUSD = 1
	return g.Service.Create(ctx, in)
}

func newGateway(t *testing.T, factoryID string) gateway {
	t.Helper()
	dsn := os.Getenv("AEGIS_TEST_PG")
	if dsn == "" {
		t.Skip("set AEGIS_TEST_PG to run")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	store := oneFactory{workitem.NewPostgresStore(pool), definition.Snapshot{ID: "fdef_x", FactoryID: factoryID, WorkspaceID: "ws_p", Files: []definition.File{
		{Path: "factory.yaml", Content: proposalFactory},
		{Path: "workers/foreman/worker.md", Content: "---\nworkerRole: foreman\n---\n\nForeman.\n"},
		{Path: "workers/impl/worker.md", Content: "---\nworkerRole: custom\n---\n\nImplementer.\n"},
	}}, pool}
	return gateway{PostgresStore{&publish.PostgresStore{Pool: pool}}, workitem.NewService(workitem.Config{Store: store, Factory: store})}
}

func factoryName() string { return fmt.Sprintf("fac_p%d", time.Now().UnixNano()) }

func proposal(factoryID string, n int) Proposal {
	return Proposal{WorkspaceID: "ws_p", FactoryID: factoryID, Origin: fmt.Sprintf("scan:%d", n), Source: "scan-bugs", ScanItemID: "wi_scan", Repo: "acme/app",
		Stage: "fix", Title: fmt.Sprintf("Finding %d", n), Body: "It says 5.", Files: []string{"docs/a.md"}, Evidence: "docs/a.md:1", Risk: "low"}
}

func (g gateway) policy(t *testing.T, factoryID string, a publish.Acceptance) {
	t.Helper()
	if err := g.SaveSettings(t.Context(), factoryID, "ws_p", "usr_owner", publish.Settings{MaxOpenPRs: 5, Acceptance: &a}); err != nil {
		t.Fatal(err)
	}
}

func (g gateway) propose(t *testing.T, p Proposal) (Proposal, string) {
	t.Helper()
	out, dropped, err := g.Propose(t.Context(), p, g)
	if err != nil {
		t.Fatal(err)
	}
	return out, dropped
}

// Two gateways, with a scan each and more goroutines than connections.
func TestScansAtOnceNeverExceedTheLimits(t *testing.T) {
	for name, limit := range map[string]publish.Acceptance{
		"open":  {Auto: true, MaxRisk: "high", MaxOpen: 3},
		"total": {Auto: true, MaxRisk: "high", MaxTotal: 3},
	} {
		t.Run(name, func(t *testing.T) {
			factoryID := factoryName()
			gateways := []gateway{newGateway(t, factoryID), newGateway(t, factoryID)}
			gateways[0].policy(t, factoryID, limit)
			var wg sync.WaitGroup
			for i := range 40 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					// Each finding comes twice, once per gateway.
					if _, _, err := gateways[i%2].Propose(t.Context(), proposal(factoryID, i/2), gateways[i%2]); err != nil {
						t.Error(err)
					}
				}()
			}
			wg.Wait()
			var items, accepted, waiting int
			if err := gateways[0].Pool.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM work_items WHERE factory_id = $1),
				count(*) FILTER (WHERE state = 'accepted'), count(*) FILTER (WHERE state = 'waiting') FROM factory_proposals WHERE factory_id = $1`, factoryID).
				Scan(&items, &accepted, &waiting); err != nil {
				t.Fatal(err)
			}
			if items != 3 || accepted != 3 || waiting != 17 {
				t.Fatalf("%d items, %d accepted, %d waiting; want 3, 3, 17", items, accepted, waiting)
			}
		})
	}
}

func TestEachLimitLeavesTheProposalToAPerson(t *testing.T) {
	past := time.Now().Add(-time.Hour)
	for name, tc := range map[string]struct {
		a    publish.Acceptance
		want string
	}{
		"nobody set one": {publish.Acceptance{}, publish.WaitPolicyOff},
		"all is allowed": {publish.Acceptance{Auto: true, MaxRisk: "low", Sources: []string{"scan-bugs"}, Paths: []string{"docs/**"}, MaxOpen: 5, MaxTotal: 9}, ""},
		"expired":        {publish.Acceptance{Auto: true, MaxRisk: "low", ExpiresAt: &past}, publish.WaitExpired},
		"other source":   {publish.Acceptance{Auto: true, MaxRisk: "low", Sources: []string{"scan-tidy"}}, publish.WaitSource},
		"other path":     {publish.Acceptance{Auto: true, MaxRisk: "low", Paths: []string{"docs/*.txt"}}, publish.WaitPath},
	} {
		t.Run(name, func(t *testing.T) {
			factoryID := factoryName()
			g := newGateway(t, factoryID)
			if name != "nobody set one" {
				g.policy(t, factoryID, tc.a)
			}
			p, dropped := g.propose(t, proposal(factoryID, 1))
			if dropped != "" || p.WaitingFor != tc.want || (tc.want == "") != (p.WorkItemID != "") {
				t.Errorf("dropped = %q, proposal = %+v, want %q", dropped, p, tc.want)
			}
			risky := proposal(factoryID, 2)
			risky.Risk = "high"
			if tc.want == "" {
				if p, _ = g.propose(t, risky); p.WaitingFor != publish.WaitRisk {
					t.Errorf("high risk: %+v", p)
				}
			}
		})
	}
}

func TestAPersonDecides(t *testing.T) {
	ctx, factoryID := t.Context(), factoryName()
	g := newGateway(t, factoryID)
	first, _ := g.propose(t, proposal(factoryID, 1))
	if again, dropped := g.propose(t, proposal(factoryID, 1)); again.ID != first.ID || dropped != "" {
		t.Fatalf("proposed twice: %+v %q", again, dropped)
	}
	if _, err := g.Decide(ctx, "fac_other", first.ID, true, "usr_a", "", g); !errors.Is(err, ErrProposalNotFound) {
		t.Fatalf("another factory: %v", err)
	}
	got, err := g.Decide(ctx, factoryID, first.ID, true, "usr_a", "worth it", g)
	if err != nil || got.State != Accepted || got.DecidedBy != "usr_a" || got.Policy != nil {
		t.Fatalf("err = %v, %+v", err, got)
	}
	wi, err := g.Service.Get(ctx, got.WorkItemID)
	if err != nil || wi.State != workitem.StateQueued || wi.CreatedBy != "usr_a" || wi.SourceRef["accepted_by"] != "usr_a" || !strings.Contains(wi.Body, "It says 5.") {
		t.Fatalf("err = %v, item = %+v", err, wi)
	}
	if _, err := g.Decide(ctx, factoryID, first.ID, false, "usr_a", "no", g); !errors.Is(err, ErrProposalDecided) {
		t.Fatalf("decided twice: %v", err)
	}

	second, _ := g.propose(t, proposal(factoryID, 2))
	if _, err := g.Decide(ctx, factoryID, second.ID, false, "usr_a", "on purpose", g); err != nil {
		t.Fatal(err)
	}
	g.policy(t, factoryID, publish.Acceptance{Auto: true, MaxRisk: "high"})
	age := func(id, days string) {
		if _, err := g.Pool.Exec(ctx, `UPDATE factory_proposals SET created_at = NOW() - $2::interval, decided_at = decided_at - $2::interval WHERE id = $1`, id, days); err != nil {
			t.Fatal(err)
		}
	}
	age(second.ID, "60 days")
	if _, dropped := g.propose(t, proposal(factoryID, 2)); !strings.Contains(dropped, "on purpose") {
		t.Fatalf("a refused place came back: %q", dropped)
	}
	age(second.ID, "40 days")
	if p, _ := g.propose(t, proposal(factoryID, 2)); p.DecidedBy != ByPolicy || p.Policy == nil || p.Policy.UpdatedBy != "usr_owner" {
		t.Fatalf("accepted by = %+v", p)
	}

	// What nobody looks at ends by itself, and cannot be accepted any more.
	g.policy(t, factoryID, publish.Acceptance{MaxRisk: "low"})
	third, _ := g.propose(t, proposal(factoryID, 3))
	age(third.ID, "31 days")
	if _, err := g.Decide(ctx, factoryID, third.ID, true, "usr_a", "", g); err == nil {
		t.Fatal("an old proposal was accepted")
	}
	if waiting, err := g.Proposals(ctx, factoryID, true); err != nil || len(waiting) != 0 {
		t.Fatalf("err = %v, waiting = %+v", err, waiting)
	}
	if p, _ := g.propose(t, proposal(factoryID, 3)); p.ID == third.ID || p.State != Waiting {
		t.Fatalf("a new scan finds it again: %+v", p)
	}
	report, err := g.Proposals(ctx, factoryID, false)
	if err != nil || len(report) != 4 || report[0].State != Waiting {
		t.Fatalf("err = %v, all = %+v", err, report)
	}
}
