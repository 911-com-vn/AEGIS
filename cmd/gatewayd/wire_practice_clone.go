package main

import (
	"context"
	"fmt"
	"log"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"

	"github.com/aegis/aegis/internal/factory/eval"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

var safeTrialIdentRe = regexp.MustCompile(`[^a-z0-9_]+`)

// pgPracticeCloneManager creates and drops isolated ephemeral Postgres trial
// databases (`aegis_trial_<id>`) cloned from an allowlisted template DB (F18 B8
// / F18-F1). It is strictly opt-in: only constructed when BOTH
// AEGIS_PRACTICE_ADMIN_DSN and AEGIS_PRACTICE_TEMPLATE_ALLOWLIST are set.
type pgPracticeCloneManager struct {
	adminDSN string
}

func newPracticeCloneManagerFromEnv() eval.PracticeCloneManager {
	adminDSN := strings.TrimSpace(os.Getenv("AEGIS_PRACTICE_ADMIN_DSN"))
	allowlist := strings.TrimSpace(os.Getenv("AEGIS_PRACTICE_TEMPLATE_ALLOWLIST"))
	if adminDSN == "" || allowlist == "" {
		return nil
	}
	log.Printf("gatewayd: F18 practice clone manager enabled (allowlist=%s)", allowlist)
	return &pgPracticeCloneManager{adminDSN: adminDSN}
}

func practiceDBName(trialID string) string {
	clean := safeTrialIdentRe.ReplaceAllString(strings.ToLower(strings.TrimSpace(trialID)), "_")
	clean = strings.Trim(clean, "_")
	if len(clean) > 40 {
		clean = clean[:40]
	}
	if clean == "" {
		clean = fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return "aegis_trial_" + clean
}

func (m *pgPracticeCloneManager) Create(ctx context.Context, trialID, templateDB string) (string, error) {
	if !eval.IsPracticeTemplateAllowed(templateDB, os.Environ()) {
		return "", fmt.Errorf("practice_clone_disallowed: template %q not allowlisted", templateDB)
	}
	dbName := practiceDBName(trialID)
	if !eval.IsPracticeCloneDBName(dbName) {
		return "", fmt.Errorf("invalid practice clone db name %q", dbName)
	}
	conn, err := pgx.Connect(ctx, m.adminDSN)
	if err != nil {
		return "", fmt.Errorf("practice clone admin connect: %w", err)
	}
	defer func() { _ = conn.Close(ctx) }()

	// Identifiers are strictly validated by IsPracticeCloneDBName + IsPracticeTemplateAllowed.
	sql := fmt.Sprintf("CREATE DATABASE %s WITH TEMPLATE %s", pgx.Identifier{dbName}.Sanitize(), pgx.Identifier{templateDB}.Sanitize())
	if _, err := conn.Exec(ctx, sql); err != nil {
		return "", fmt.Errorf("create practice clone %s: %w", dbName, err)
	}
	u, err := url.Parse(m.adminDSN)
	if err != nil {
		return "", err
	}
	u.Path = "/" + dbName
	return u.String(), nil
}

func (m *pgPracticeCloneManager) Drop(ctx context.Context, trialID string) error {
	dbName := practiceDBName(trialID)
	if !eval.IsPracticeCloneDBName(dbName) {
		return nil
	}
	conn, err := pgx.Connect(ctx, m.adminDSN)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close(ctx) }()
	_, err = conn.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", pgx.Identifier{dbName}.Sanitize()))
	return err
}

func (m *pgPracticeCloneManager) Reconcile(ctx context.Context, _ time.Duration) (int, error) {
	pool, err := pgxpool.New(ctx, m.adminDSN)
	if err != nil {
		return 0, err
	}
	defer pool.Close()
	rows, err := pool.Query(ctx, `SELECT datname FROM pg_database WHERE datname LIKE 'aegis_trial_%'`)
	if err != nil {
		return 0, err
	}
	var names []string
	for rows.Next() {
		var name string
		if rows.Scan(&name) == nil && eval.IsPracticeCloneDBName(name) {
			names = append(names, name)
		}
	}
	rows.Close()
	dropped := 0
	for _, name := range names {
		if _, err := pool.Exec(ctx, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", pgx.Identifier{name}.Sanitize())); err == nil {
			dropped++
		}
	}
	return dropped, nil
}
