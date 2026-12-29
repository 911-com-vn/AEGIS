// aegis CLI (F4 design D3). Subcommands for F4:
//
//	aegis approval list [--workspace <ws>] [--state <pending|approved|denied|expired>]
//	aegis approval show <id>
//	aegis approval approve <id> [--reason <text>]
//	aegis approval reject <id> --reason <text>
//
// All commands hit the Gateway over HTTP (default: AEGIS_GATEWAY_URL,
// usually http://localhost:8443). Auth: uses AEGIS_OIDC_TOKEN env var
// (F3 OIDC bearer).
package main

import (
	"fmt"
	"os"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}
	sub := os.Args[1]
	switch sub {
	case "approval":
		runApproval(os.Args[2:])
	case "audit":
		runAudit(os.Args[2:])
	case "factory":
		runFactory(os.Args[2:])
	case "connect":
		runConnect(os.Args[2:])
	case "disconnect":
		runDisconnect(os.Args[2:])
	case "status":
		runConnectStatus(os.Args[2:])
	case "-h", "--help", "help":
		usage()
	default:
		fmt.Fprintf(os.Stderr, "unknown subcommand: %s\n", sub)
		usage()
		os.Exit(2)
	}
}

func runAudit(args []string) {
	if len(args) == 0 || args[0] == "-h" || args[0] == "--help" {
		fmt.Fprintln(os.Stderr, `aegis audit <subcommand>

subcommands:
  verify     [--dsn <postgres://...>] [--from-seq N] [--limit N]
             Walk the audit_ledger chain end-to-end and verify each
             row_hash = SHA-256(prev_hash || canonical_event). P1-C5.`)
		os.Exit(2)
	}
	switch args[0] {
	case "verify":
		runAuditVerify(args[1:])
	default:
		fmt.Fprintf(os.Stderr, "aegis audit: unknown subcommand %s\n", args[0])
		os.Exit(2)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, `aegis CLI (F5)

usage: aegis <subcommand> [args]

subcommands:
  approval      manage capability approvals
    list        [--workspace <ws>] [--state <pending|approved|denied|expired>]
    pending     [--workspace <ws>]              (state=pending shortcut)
    show <id>
    approve <id> [--reason <text>]
    reject <id> --reason <text>
  audit         verify the audit_ledger hash chain (P1-C5)
    verify     [--dsn <postgres://...>] [--from-seq N] [--limit N]
  factory       validate a factory definition tree offline: validate <path> [--json] [--github-annotations] [--quiet] [--max-errors N]
  connect       connect local coding clients (claude-code, claude-desktop, codex, cursor) to AEGIS MCP
  disconnect    remove AEGIS MCP entries from local coding clients
  status        verify live MCP connectivity for connected local coding clients`)
}

func runApproval(args []string) {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "aegis approval: missing subcommand (list|show|approve|reject|pending)")
		os.Exit(2)
	}
	action := args[0]
	rest := args[1:]
	switch action {
	case "list":
		approvalListCmd(rest)
	case "show":
		approvalShowCmd(rest)
	case "approve":
		approvalDecideCmd(rest, true)
	case "reject":
		approvalDecideCmd(rest, false)
	case "pending":
		approvalPendingCmd(rest)
	default:
		fmt.Fprintf(os.Stderr, "aegis approval: unknown action %s\n", action)
		os.Exit(2)
	}
}
