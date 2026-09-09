// cmd/aegis-cli/audit_verify.go — P1-C5: `aegis audit verify` CLI.
//
// Walks the audit_ledger chain end-to-end and reports the first row
// where the prev_hash doesn't match the previous row's row_hash, or
// where HashChain(prev_hash, event) doesn't match row_hash. P1-C5
// closes the F0-F11 review's C5: audit chain is now serialized via
// transaction-scoped advisory lock + UNIQUE(prev_hash) and the
// verify CLI proves the chain is intact byte-for-byte.
//
// Usage:
//
//	aegis audit verify --dsn 'postgres://...'
//	aegis audit verify --dsn '...' --from-seq 1000
//
// Exit code 0 on intact chain; non-zero on any break (with details on
// stdout).
package main

import (
	"context"
	"flag"
	"fmt"
	"os"

	"github.com/aegis/aegis/internal/audit"
)

func runAuditVerify(args []string) {
	fs := flag.NewFlagSet("audit-verify", flag.ExitOnError)
	dsn := fs.String("dsn", os.Getenv("AEGIS_PG_DSN"), "Postgres DSN (defaults to $AEGIS_PG_DSN)")
	fromSeq := fs.Int64("from-seq", 0, "start verification at this ledger_seq (default 0)")
	limit := fs.Int("limit", 10000, "max rows to load in one pass (default 10000)")
	_ = fs.Parse(args)

	if *dsn == "" {
		fmt.Fprintln(os.Stderr, "aegis audit verify: --dsn is required (or set $AEGIS_PG_DSN)")
		os.Exit(2)
	}

	ctx := context.Background()
	ledger, err := audit.NewPostgresLedger(ctx, *dsn)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aegis audit verify: connect: %v\n", err)
		os.Exit(1)
	}
	defer ledger.Close()

	rows, err := ledger.ReplayChain(ctx, *fromSeq, *limit)
	if err != nil {
		fmt.Fprintf(os.Stderr, "aegis audit verify: replay: %v\n", err)
		os.Exit(1)
	}
	fmt.Printf("aegis audit verify: loaded %d rows (from seq >= %d)\n", len(rows), *fromSeq)

	brokenAt, expected, got := audit.VerifyChain(rows)
	if brokenAt >= 0 {
		fmt.Printf(
			"aegis audit verify: CHAIN BROKEN at row %d (seq %d)\n  expected: %s\n  got:      %s\n",
			brokenAt, rows[brokenAt].Seq,
			audit.EncodeHash(expected), audit.EncodeHash(got),
		)
		os.Exit(1)
	}
	fmt.Printf("aegis audit verify: chain intact (%d rows verified)\n", len(rows))
}
