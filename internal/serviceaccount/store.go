package serviceaccount

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/factory/spendlimit"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Store keeps the accounts in Postgres. Its writes expect that CheckManager let
// the actor through.
type Store struct {
	Pool *pgxpool.Pool
	Now  func() time.Time // nil = time.Now
}

func (s *Store) now() time.Time {
	if s.Now != nil {
		return s.Now().UTC()
	}
	return time.Now().UTC()
}

func randomID(prefix string) string {
	var b [10]byte
	_, _ = rand.Read(b[:]) // never fails
	return prefix + hex.EncodeToString(b[:])
}

const accountColumns = `a.id, a.workspace_id, a.name, a.scopes, COALESCE(a.factory_id, ''), a.state, a.expires_at,
	a.created_by, a.created_at, a.last_used_at, COALESCE(p.suspended, FALSE),
	(SELECT l.limit_usd::float8 FROM principal_spend_limits l
	  WHERE l.workspace_id = a.workspace_id AND l.principal_id = a.id AND l.mode = 'custom_limit')`

const accountFrom = ` FROM service_accounts a LEFT JOIN principals p ON p.principal_id = a.id `

func (s *Store) scan(row pgx.CollectableRow) (Account, error) {
	a := Account{Tokens: []Token{}, Assignments: []Assignment{}}
	var suspended bool
	err := row.Scan(&a.ID, &a.WorkspaceID, &a.Name, &a.Scopes, &a.FactoryID, &a.State, &a.ExpiresAt,
		&a.CreatedBy, &a.CreatedAt, &a.LastUsedAt, &suspended, &a.SpendLimitUSD)
	a.Blocked = blocked(a.State, a.ExpiresAt, suspended, s.now())
	return a, err
}

// List returns the accounts of a workspace with their tokens and assignments.
func (s *Store) List(ctx context.Context, workspaceID string) ([]Account, error) {
	return s.load(ctx, `a.workspace_id = $1`, workspaceID)
}

func (s *Store) Get(ctx context.Context, id string) (Account, error) {
	list, err := s.load(ctx, `a.id = $1`, id)
	if err == nil && len(list) == 0 {
		err = ErrNotFound
	}
	if err != nil {
		return Account{}, err
	}
	return list[0], nil
}

func (s *Store) load(ctx context.Context, where, arg string) ([]Account, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+accountColumns+accountFrom+`WHERE `+where+` ORDER BY a.state = 'revoked', a.name, a.created_at DESC`, arg)
	if err != nil {
		return nil, err
	}
	accounts, err := pgx.CollectRows(rows, s.scan)
	if err != nil || len(accounts) == 0 {
		return []Account{}, err
	}
	at := map[string]*Account{}
	ids := []string{}
	for i := range accounts {
		at[accounts[i].ID] = &accounts[i]
		ids = append(ids, accounts[i].ID)
	}
	if rows, err = s.Pool.Query(ctx, `SELECT `+tokenColumns+` FROM service_account_tokens WHERE account_id = ANY($1) ORDER BY created_at DESC`, ids); err != nil {
		return nil, err
	}
	tokens, err := pgx.CollectRows(rows, scanToken)
	if err != nil {
		return nil, err
	}
	for _, t := range tokens {
		at[t.AccountID].Tokens = append(at[t.AccountID].Tokens, t)
	}
	if rows, err = s.Pool.Query(ctx, `SELECT target_kind, target_id, account_id FROM service_account_assignments WHERE account_id = ANY($1) ORDER BY 1, 2`, ids); err != nil {
		return nil, err
	}
	assigned, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Assignment])
	if err != nil {
		return nil, err
	}
	for _, x := range assigned {
		at[x.AccountID].Assignments = append(at[x.AccountID].Assignments, x)
	}
	spend := spendlimit.NewPostgresStore(s.Pool)
	policies := map[string]spendlimit.Policy{}
	for i := range accounts {
		a := &accounts[i]
		policy, ok := policies[a.WorkspaceID]
		if !ok {
			if policy, err = spend.GetPolicy(ctx, a.WorkspaceID); err != nil {
				return nil, err
			}
			policies[a.WorkspaceID] = policy
		}
		spent, err := spend.SpentTenths(ctx, spendlimit.PrincipalTaskKey(a.WorkspaceID, a.ID, spendlimit.PeriodKey(policy.Period, s.now())))
		if err != nil {
			return nil, err
		}
		a.SpentUSD = float64(spent) / 1000
	}
	return accounts, nil
}

// Create makes an account, and its first token when the request asks for one.
func (s *Store) Create(ctx context.Context, actor auth.Principal, req CreateRequest) (Account, *IssuedToken, error) {
	if err := CheckManager(actor, req.WorkspaceID); err != nil {
		return Account{}, nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" || len(name) > 80 {
		return Account{}, nil, fmt.Errorf("%w: a name of 1 to 80 characters is needed", ErrInvalid)
	}
	scopes, err := checkScopes(actor, req.Scopes, req.FactoryID)
	if err != nil {
		return Account{}, nil, err
	}
	if req.ExpiresAt != nil && !req.ExpiresAt.After(s.now()) {
		return Account{}, nil, fmt.Errorf("%w: expires_at is in the past", ErrInvalid)
	}
	id := randomID(IDPrefix)
	var issued *IssuedToken
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		if req.FactoryID != "" {
			if err := factoryInWorkspace(ctx, tx, req.FactoryID, req.WorkspaceID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `INSERT INTO service_accounts (id, workspace_id, name, scopes, factory_id, expires_at, created_by, updated_by)
			VALUES ($1,$2,$3,$4,NULLIF($5,''),$6,$7,$7)`, id, req.WorkspaceID, name, scopes, req.FactoryID, req.ExpiresAt, actor.ID)
		var pg *pgconn.PgError
		if errors.As(err, &pg) && pg.Code == "23505" {
			return ErrConflict
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO principals (principal_id, kind, display_name, workspaces) VALUES ($1, 'service', $2, jsonb_build_array($3::text))`,
			id, name, req.WorkspaceID); err != nil {
			return err
		}
		if req.SpendLimitUSD != nil {
			if err := setSpendLimit(ctx, tx, req.WorkspaceID, id, *req.SpendLimitUSD, actor.ID); err != nil {
				return err
			}
		}
		if req.Token != nil {
			issued, err = s.insertToken(ctx, tx, id, *req.Token, actor.ID)
		}
		return err
	})
	if err != nil {
		return Account{}, nil, err
	}
	acc, err := s.Get(ctx, id)
	return acc, issued, err
}

func factoryInWorkspace(ctx context.Context, tx pgx.Tx, factoryID, workspaceID string) error {
	var ok bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM factories WHERE id = $1 AND workspace_id = $2)`, factoryID, workspaceID).Scan(&ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("%w: factory %q is not in this workspace", ErrInvalid, factoryID)
	}
	return nil
}

func setSpendLimit(ctx context.Context, tx pgx.Tx, workspaceID, id string, usd float64, by string) error {
	if usd < 0 || usd > 1e9 || math.IsNaN(usd) {
		return fmt.Errorf("%w: spend_limit_usd must not be negative", ErrInvalid)
	}
	_, err := tx.Exec(ctx, `INSERT INTO principal_spend_limits (workspace_id, principal_id, mode, limit_usd, updated_by)
		VALUES ($1,$2,'custom_limit',$3,$4)
		ON CONFLICT (workspace_id, principal_id) DO UPDATE SET mode = 'custom_limit', limit_usd = EXCLUDED.limit_usd, updated_by = EXCLUDED.updated_by, updated_at = NOW()`,
		workspaceID, id, usd, by)
	return err
}

// lock reads the account for a change. A revoked account is not changed again.
func lock(ctx context.Context, tx pgx.Tx, id string) (workspaceID, factoryID string, err error) {
	var state string
	err = tx.QueryRow(ctx, `SELECT workspace_id, COALESCE(factory_id, ''), state FROM service_accounts WHERE id = $1 FOR UPDATE`, id).Scan(&workspaceID, &factoryID, &state)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", ErrNotFound
	}
	if err == nil && state == StateRevoked {
		err = ErrRevoked
	}
	return workspaceID, factoryID, err
}

// Update changes what the request names. Revoking cannot be undone and ends
// every token.
func (s *Store) Update(ctx context.Context, actor auth.Principal, id string, req UpdateRequest) (Account, error) {
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		ws, factoryID, err := lock(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := CheckManager(actor, ws); err != nil {
			return err
		}
		switch req.State {
		case "", StateActive, StateDisabled, StateRevoked:
		default:
			return fmt.Errorf("%w: state %q", ErrInvalid, req.State)
		}
		var scopes []string
		if req.Scopes != nil {
			if scopes, err = checkScopes(actor, req.Scopes, factoryID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE service_accounts SET state = COALESCE(NULLIF($2,''), state), scopes = COALESCE($3, scopes),
			expires_at = CASE WHEN $5 THEN NULL ELSE COALESCE($4, expires_at) END, updated_by = $6, updated_at = NOW() WHERE id = $1`,
			id, req.State, scopes, req.ExpiresAt, req.NoExpiry, actor.ID); err != nil {
			return err
		}
		if req.State == StateRevoked {
			if _, err := tx.Exec(ctx, `UPDATE service_account_tokens SET revoked_at = NOW(), revoked_by = $2 WHERE account_id = $1 AND revoked_at IS NULL`, id, actor.ID); err != nil {
				return err
			}
		}
		if req.NoSpendLimit {
			_, err = tx.Exec(ctx, `DELETE FROM principal_spend_limits WHERE workspace_id = $1 AND principal_id = $2`, ws, id)
		} else if req.SpendLimitUSD != nil {
			err = setSpendLimit(ctx, tx, ws, id, *req.SpendLimitUSD, actor.ID)
		}
		return err
	})
	if err != nil {
		return Account{}, err
	}
	return s.Get(ctx, id)
}

// Assign makes the unattended work of a factory or an automation run as an
// account. An empty account ID takes the assignment away.
func (s *Store) Assign(ctx context.Context, actor auth.Principal, x Assignment) (workspaceID string, err error) {
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		var factoryID string
		var err error
		switch x.TargetKind {
		case TargetFactory:
			factoryID = x.TargetID
			err = tx.QueryRow(ctx, `SELECT workspace_id FROM factories WHERE id = $1`, x.TargetID).Scan(&workspaceID)
		case TargetAutomation:
			err = tx.QueryRow(ctx, `SELECT workspace_id, COALESCE(factory_id, '') FROM automations WHERE id = $1`, x.TargetID).Scan(&workspaceID, &factoryID)
		default:
			return fmt.Errorf("%w: target_kind %q", ErrInvalid, x.TargetKind)
		}
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNotFound
		}
		if err != nil {
			return err
		}
		if err := CheckManager(actor, workspaceID); err != nil {
			return err
		}
		if x.AccountID == "" {
			_, err = tx.Exec(ctx, `DELETE FROM service_account_assignments WHERE target_kind = $1 AND target_id = $2`, x.TargetKind, x.TargetID)
			return err
		}
		ws, bound, err := lock(ctx, tx, x.AccountID)
		if err != nil {
			return err
		}
		if ws != workspaceID {
			return ErrNotFound
		}
		if bound != "" && bound != factoryID {
			return fmt.Errorf("%w: the account belongs to another factory", ErrInvalid)
		}
		_, err = tx.Exec(ctx, `INSERT INTO service_account_assignments (target_kind, target_id, account_id, assigned_by) VALUES ($1,$2,$3,$4)
			ON CONFLICT (target_kind, target_id) DO UPDATE SET account_id = EXCLUDED.account_id, assigned_by = EXCLUDED.assigned_by, assigned_at = NOW()`,
			x.TargetKind, x.TargetID, x.AccountID, actor.ID)
		return err
	})
	return workspaceID, err
}

// RunsAs returns the account that unattended work runs as, or "". What an
// automation names goes before what its factory names.
func (s *Store) RunsAs(ctx context.Context, factoryID, automationID string) (string, error) {
	var id string
	err := s.Pool.QueryRow(ctx, `SELECT account_id FROM service_account_assignments
		WHERE (target_kind = 'automation' AND target_id = $1) OR (target_kind = 'factory' AND target_id = $2)
		ORDER BY target_kind LIMIT 1`, automationID, factoryID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return id, err
}

// Blocked says why the account may not act now, or "".
func (s *Store) Blocked(ctx context.Context, id string) (string, error) {
	_, why, err := s.Principal(ctx, id)
	return why, err
}

// Principal is who the account is for the rest of the gateway. It is a machine
// like an agent, so whatever is closed to agents is closed to it.
func (s *Store) Principal(ctx context.Context, id string) (auth.Principal, string, error) {
	rows, err := s.Pool.Query(ctx, `SELECT `+accountColumns+accountFrom+`WHERE a.id = $1`, id)
	if err != nil {
		return auth.Principal{}, "", err
	}
	a, err := pgx.CollectExactlyOneRow(rows, s.scan)
	if errors.Is(err, pgx.ErrNoRows) {
		return auth.Principal{}, "service_account_unknown", nil
	}
	if err != nil {
		return auth.Principal{}, "", err
	}
	return a.principal(), a.Blocked, nil
}

func (a Account) principal() auth.Principal {
	return auth.Principal{ID: a.ID, Kind: auth.KindAgent, DisplayName: a.Name, Workspaces: []string{a.WorkspaceID},
		Flags: a.Scopes, DeptID: "dpt_default", ServiceAccountID: a.ID, FactoryID: a.FactoryID}
}

// Used notes that work ran as the account.
func (s *Store) Used(ctx context.Context, id string) error {
	_, err := s.Pool.Exec(ctx, `UPDATE service_accounts SET last_used_at = NOW() WHERE id = $1 AND (last_used_at IS NULL OR last_used_at < NOW() - INTERVAL '1 minute')`, id)
	return err
}

// WorkItemFactory returns the factory of a work item, or "".
func (s *Store) WorkItemFactory(ctx context.Context, id string) (string, error) {
	var f string
	err := s.Pool.QueryRow(ctx, `SELECT factory_id FROM work_items WHERE id = $1`, id).Scan(&f)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	return f, err
}

const tokenColumns = `id, account_id, name, prefix, created_by, created_at, expires_at, last_used_at, revoked_at`

func scanToken(row pgx.CollectableRow) (Token, error) { return pgx.RowToStructByPos[Token](row) }

func hashToken(raw string) []byte {
	sum := sha256.Sum256([]byte(raw))
	return sum[:]
}

func (s *Store) insertToken(ctx context.Context, tx pgx.Tx, accountID string, req TokenRequest, by string) (*IssuedToken, error) {
	life, err := req.lifetime()
	if err != nil {
		return nil, err
	}
	var live int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM service_account_tokens WHERE account_id = $1 AND revoked_at IS NULL AND expires_at > NOW()`, accountID).Scan(&live); err != nil {
		return nil, err
	}
	if live >= maxLiveTokens {
		return nil, fmt.Errorf("%w: the account has %d tokens already; revoke one first", ErrInvalid, live)
	}
	var b [32]byte
	_, _ = rand.Read(b[:]) // never fails
	secret := auth.ServiceTokenPrefix + base64.RawURLEncoding.EncodeToString(b[:])
	rows, err := tx.Query(ctx, `INSERT INTO service_account_tokens (id, account_id, name, prefix, token_hash, created_by, expires_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING `+tokenColumns,
		randomID("sat_"), accountID, strings.TrimSpace(req.Name), secret[:len(auth.ServiceTokenPrefix)+6], hashToken(secret), by, s.now().Add(life))
	if err != nil {
		return nil, err
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanToken)
	return &IssuedToken{Token: t, Secret: secret}, err
}

// CreateToken makes one more token for an account.
func (s *Store) CreateToken(ctx context.Context, actor auth.Principal, accountID string, req TokenRequest) (*IssuedToken, error) {
	var out *IssuedToken
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		ws, _, err := lock(ctx, tx, accountID)
		if err != nil {
			return err
		}
		if err := CheckManager(actor, ws); err != nil {
			return err
		}
		out, err = s.insertToken(ctx, tx, accountID, req, actor.ID)
		return err
	})
	return out, err
}

// RotateToken replaces a live token by a new one of the same name and lifetime.
// The old one stops working at once.
func (s *Store) RotateToken(ctx context.Context, actor auth.Principal, accountID, tokenID string) (*IssuedToken, error) {
	var out *IssuedToken
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		old, err := s.endToken(ctx, tx, actor, accountID, tokenID)
		if err != nil {
			return err
		}
		days := int(math.Round(old.ExpiresAt.Sub(old.CreatedAt).Hours() / 24))
		out, err = s.insertToken(ctx, tx, accountID, TokenRequest{Name: old.Name, ExpiresInDays: min(max(days, 1), MaxTokenDays)}, actor.ID)
		return err
	})
	return out, err
}

func (s *Store) RevokeToken(ctx context.Context, actor auth.Principal, accountID, tokenID string) error {
	return pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		_, err := s.endToken(ctx, tx, actor, accountID, tokenID)
		return err
	})
}

func (s *Store) endToken(ctx context.Context, tx pgx.Tx, actor auth.Principal, accountID, tokenID string) (Token, error) {
	ws, _, err := lock(ctx, tx, accountID)
	if err != nil {
		return Token{}, err
	}
	if err := CheckManager(actor, ws); err != nil {
		return Token{}, err
	}
	rows, err := tx.Query(ctx, `UPDATE service_account_tokens SET revoked_at = NOW(), revoked_by = $3
		WHERE id = $1 AND account_id = $2 AND revoked_at IS NULL RETURNING `+tokenColumns, tokenID, accountID, actor.ID)
	if err != nil {
		return Token{}, err
	}
	t, err := pgx.CollectExactlyOneRow(rows, scanToken)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNotFound
	}
	return t, err
}
