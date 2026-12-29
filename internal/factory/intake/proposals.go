package intake

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/factory/publish"
	"github.com/aegis/aegis/internal/factory/workitem"
)

// States of a proposal.
const (
	Waiting  = "waiting"
	Accepted = "accepted"
	Refused  = "refused"
	Expired  = "expired"
)

const (
	// ProposalTTL is how long a proposal waits for a person.
	ProposalTTL = 30 * 24 * time.Hour
	// refusedPeriod is how long a refused place is left alone. It is longer than
	// quietPeriod: a person looked at exactly this.
	refusedPeriod = 90 * 24 * time.Hour
	// ByPolicy is who decided when no person did.
	ByPolicy = "policy"
)

var (
	ErrProposalNotFound = errors.New("proposal_not_found")
	ErrProposalDecided  = errors.New("proposal_already_decided")
)

// Proposal is work that a factory found by itself. It is no work item before
// somebody accepts it, so it cannot run and costs nothing.
type Proposal struct {
	ID          string   `json:"id"`
	WorkspaceID string   `json:"workspace_id"`
	FactoryID   string   `json:"factory_id"`
	Origin      string   `json:"-"`
	Source      string   `json:"source"`
	ScanItemID  string   `json:"scan_item_id"`
	Repo        string   `json:"repo"`
	Stage       string   `json:"stage"`
	Title       string   `json:"title"`
	Body        string   `json:"body"`
	Files       []string `json:"files"`
	Evidence    string   `json:"evidence"`
	Risk        string   `json:"risk"`
	State       string   `json:"state"`
	// WaitingFor is why the policy left it to a person (publish.Wait…).
	WaitingFor string              `json:"waiting_for,omitempty"`
	DecidedBy  string              `json:"decided_by,omitempty"`
	DecidedAt  *time.Time          `json:"decided_at,omitempty"`
	Reason     string              `json:"reason,omitempty"`
	Policy     *publish.Acceptance `json:"policy,omitempty"`
	WorkItemID string              `json:"work_item_id,omitempty"`
	CreatedAt  time.Time           `json:"created_at"`
}

// input is the work that a proposal becomes.
func (p Proposal) input(by, actorType string) workitem.CreateInput {
	return workitem.CreateInput{
		FactoryID: p.FactoryID, WorkspaceID: p.WorkspaceID, Source: "automation", CreatedBy: by, ActorType: actorType,
		Title: p.Title, StartStage: p.Stage, IdempotencyKey: p.Origin + ":" + p.ScanItemID,
		Body: "A scan of this repository found the following. The quotes in it were compared with the repository; what the scan concludes from them was not. Check that it is true before you change anything; if it is not, change nothing and say so.\n\n" +
			fence.Wrap("the finding", p.Body+"\n\nFiles: "+strings.Join(p.Files, ", ")+"\n\n"+p.Evidence),
		SourceRef: map[string]any{"origin": p.Origin, "repo": p.Repo, "scan": p.ScanItemID, "proposal": p.ID, "accepted_by": p.DecidedBy},
	}
}

// The paths that factory/risk.py calls sensitive, and those it calls harmless.
var (
	sensitivePath = regexp.MustCompile(`(?i)` + strings.Join([]string{
		`(^|/)auth(/|$|\.)`,
		`(^|/)pay(ment|ments)?(/|$|\.)`,
		`(^|/)billing(/|$|\.)`,
		`(^|/)db/migrations/`,
		`(^|/)migrations/`,
		`secret`,
		`(^|/)\.github/`,
		`(^|/)factory/risk\.py$`,
		`(^|/)policy_gate\.go$`,
		`(^|/)decision_auth\.go$`,
		`(^|/)principal_tokens\.go$`,
		`(^|/)vault_broker\.go$`,
	}, "|"))
	harmlessExt = []string{".md", ".txt", ".css", ".scss", ".svg", ".png", ".jpg", ".jpeg", ".webp"}
)

// riskOf is the lowest risk class that a change of these files can get from
// factory/risk.py. The class of the change itself is on the pull request.
func riskOf(files []string) string {
	if slices.ContainsFunc(files, sensitivePath.MatchString) {
		return "high"
	}
	for _, f := range files {
		if !slices.ContainsFunc(harmlessExt, func(ext string) bool { return strings.HasSuffix(strings.ToLower(f), ext) }) {
			return "medium"
		}
	}
	return "low"
}

func (in *Intake) audit(ctx context.Context, p Proposal) {
	if in.Ledger == nil {
		return
	}
	by := ""
	if p.Policy != nil {
		by = p.Policy.UpdatedBy
	}
	if _, err := in.Ledger.Append(ctx, audit.Event{
		OccurredAt: in.now().UTC(), WorkspaceID: p.WorkspaceID, TaskID: "fac:" + p.FactoryID, PrincipalID: createdBy,
		Action: "factory.proposal.accepted", Outcome: "ok",
		Command: fmt.Sprintf("proposal=%s; work_item=%s; by=policy of %s", p.ID, p.WorkItemID, by),
	}); err != nil {
		log.Printf("intake: audit of %s: %v", p.ID, err)
	}
}

const proposalColumns = `id, workspace_id, factory_id, origin, source, scan_item_id, repo, stage, title, body, files, evidence, risk, state,
	waiting_for, decided_by, decided_at, reason, policy, work_item_id, created_at`

func scanProposal(row pgx.CollectableRow) (Proposal, error) {
	var p Proposal
	var files, policy []byte
	err := row.Scan(&p.ID, &p.WorkspaceID, &p.FactoryID, &p.Origin, &p.Source, &p.ScanItemID, &p.Repo, &p.Stage, &p.Title, &p.Body, &files, &p.Evidence, &p.Risk, &p.State,
		&p.WaitingFor, &p.DecidedBy, &p.DecidedAt, &p.Reason, &policy, &p.WorkItemID, &p.CreatedAt)
	if err == nil {
		err = json.Unmarshal(files, &p.Files)
	}
	if err == nil && policy != nil {
		err = json.Unmarshal(policy, &p.Policy)
	}
	return p, err
}

// decide runs fn while nobody else decides on proposals of the factory. The
// work item that fn creates joins the transaction.
func (s PostgresStore) decide(ctx context.Context, factoryID string, fn func(ctx context.Context, tx pgx.Tx) error) error {
	s.Deciding.Lock()
	defer s.Deciding.Unlock()
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('factory_proposals:' || $1, 0))`, factoryID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, expire+` AND factory_id = $2`, ProposalTTL, factoryID); err != nil {
			return err
		}
		return fn(workitem.WithTx(ctx, tx), tx)
	})
}

const expire = `UPDATE factory_proposals SET state = 'expired', decided_at = NOW() WHERE state = 'waiting' AND created_at <= NOW() - $1::interval`

// ExpireProposals closes what no person looked at for ProposalTTL.
func (s PostgresStore) ExpireProposals(ctx context.Context) error {
	_, err := s.Pool.Exec(ctx, expire, ProposalTTL)
	return err
}

// Propose implements Store. A place that already waits is not proposed twice,
// but the policy looks at it again: a limit may be free by now.
func (s PostgresStore) Propose(ctx context.Context, p Proposal, items Creator) (out Proposal, dropped string, err error) {
	err = s.decide(ctx, p.FactoryID, func(ctx context.Context, tx pgx.Tx) error {
		// Another scan may have been faster since the caller looked.
		last, err := newest(ctx, tx, p.FactoryID, p.Origin)
		if err != nil {
			return err
		}
		if last != nil && time.Since(last.CreatedAt) < quietPeriod {
			dropped = "these files were already reported in the last 7 days"
			return nil
		}
		rows, err := tx.Query(ctx, `SELECT `+proposalColumns+` FROM factory_proposals WHERE factory_id = $1 AND origin = $2
			AND (state = 'waiting' OR (state = 'refused' AND decided_at > NOW() - $3::interval)) ORDER BY created_at DESC LIMIT 1`, p.FactoryID, p.Origin, refusedPeriod)
		if err != nil {
			return err
		}
		known, err := pgx.CollectRows(rows, scanProposal)
		if err != nil {
			return err
		}
		switch {
		case len(known) == 0:
			id, err := workitem.NewTaskID()
			if err != nil {
				return err
			}
			p.ID, p.State = "prop_"+strings.TrimPrefix(id, "tsk_"), Waiting
			files, err := json.Marshal(p.Files)
			if err != nil {
				return err
			}
			if err := tx.QueryRow(ctx, `INSERT INTO factory_proposals (id, workspace_id, factory_id, origin, source, scan_item_id, repo, stage, title, body, files, evidence, risk)
				VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13) RETURNING created_at`,
				p.ID, p.WorkspaceID, p.FactoryID, p.Origin, p.Source, p.ScanItemID, p.Repo, p.Stage, p.Title, p.Body, files, p.Evidence, p.Risk).Scan(&p.CreatedAt); err != nil {
				return err
			}
		case known[0].State == Refused:
			dropped = "a person refused this: " + known[0].Reason
			return nil
		default:
			p = known[0]
		}
		policy, err := publish.Policy(ctx, tx, p.FactoryID, "FOR UPDATE")
		if err != nil {
			return err
		}
		var open int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM factory_proposals p JOIN work_items w ON w.id = p.work_item_id
			WHERE p.factory_id = $1 AND p.state = 'accepted' AND w.state NOT IN ('done', 'cancelled', 'failed')`, p.FactoryID).Scan(&open); err != nil {
			return err
		}
		if p.WaitingFor = policy.WaitsFor(p.Source, p.Files, p.Risk, open, time.Now()); p.WaitingFor != "" {
			_, err := tx.Exec(ctx, `UPDATE factory_proposals SET waiting_for = $2 WHERE id = $1`, p.ID, p.WaitingFor)
			return err
		}
		p.DecidedBy, p.Policy = ByPolicy, &policy
		if err := accept(ctx, tx, &p, createdBy, "system", items); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE factory_acceptance_policies SET accepted = accepted + 1 WHERE factory_id = $1`, p.FactoryID)
		return err
	})
	return p, dropped, err
}

// Decide is the answer of a person to a proposal that waits. The limits of the
// policy do not bind a person.
func (s PostgresStore) Decide(ctx context.Context, factoryID, id string, take bool, by, reason string, items Creator) (Proposal, error) {
	var p Proposal
	err := s.decide(ctx, factoryID, func(ctx context.Context, tx pgx.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+proposalColumns+` FROM factory_proposals WHERE factory_id = $1 AND id = $2`, factoryID, id)
		if err != nil {
			return err
		}
		p, err = pgx.CollectExactlyOneRow(rows, scanProposal)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrProposalNotFound
		}
		if err != nil {
			return err
		}
		if p.State != Waiting {
			return ErrProposalDecided
		}
		p.DecidedBy, p.Reason, p.WaitingFor = by, reason, ""
		if take {
			return accept(ctx, tx, &p, by, "human", items)
		}
		p.State = Refused
		return tx.QueryRow(ctx, `UPDATE factory_proposals SET state = 'refused', waiting_for = '', decided_by = $2, decided_at = NOW(), reason = $3 WHERE id = $1 RETURNING decided_at`,
			p.ID, by, reason).Scan(&p.DecidedAt)
	})
	return p, err
}

// accept creates the work item of p, whose DecidedBy, Reason and Policy are set.
func accept(ctx context.Context, tx pgx.Tx, p *Proposal, by, actorType string, items Creator) error {
	wi, _, err := items.Create(ctx, p.input(by, actorType))
	if err != nil {
		return err
	}
	p.State, p.WorkItemID = Accepted, wi.ID
	var policy []byte
	if p.Policy != nil {
		if policy, err = json.Marshal(p.Policy); err != nil {
			return err
		}
	}
	return tx.QueryRow(ctx, `UPDATE factory_proposals SET state = 'accepted', waiting_for = '', decided_by = $2, decided_at = NOW(), reason = $3, policy = $4, work_item_id = $5
		WHERE id = $1 RETURNING decided_at`, p.ID, p.DecidedBy, p.Reason, policy, p.WorkItemID).Scan(&p.DecidedAt)
}

// Proposals lists what waits for a person, newest first, and after that the
// newest decisions unless only what waits is asked for.
func (s PostgresStore) Proposals(ctx context.Context, factoryID string, onlyWaiting bool) ([]Proposal, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+proposalColumns+` FROM factory_proposals
		WHERE factory_id = $1 AND ((state = 'waiting' AND created_at > NOW() - $2::interval) OR (state IN ('accepted', 'refused') AND NOT $3))
		ORDER BY state = 'waiting' DESC, COALESCE(decided_at, created_at) DESC LIMIT 100`, factoryID, ProposalTTL, onlyWaiting)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, scanProposal)
	if out == nil {
		out = []Proposal{}
	}
	return out, err
}
