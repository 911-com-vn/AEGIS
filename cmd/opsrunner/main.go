// Command opsrunner runs Profile A (Business Ops) structured plans with
// read-only business ContextProviders, approval gates, and audit logging (AG-23).
package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"

	"github.com/aegis/aegis/internal/opsrunner"
)

func main() {
	planPath := flag.String("plan", "", "Path to Profile A JSON plan file")
	flag.Parse()

	if *planPath == "" {
		fmt.Fprintln(os.Stderr, "usage: opsrunner --plan <plan.json>")
		os.Exit(2)
	}
	raw, err := os.ReadFile(*planPath)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: read plan: %v\n", err)
		os.Exit(1)
	}
	var plan opsrunner.Plan
	if err := json.Unmarshal(raw, &plan); err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: parse plan: %v\n", err)
		os.Exit(1)
	}
	runner := &opsrunner.Runner{}
	results, err := runner.Execute(context.Background(), plan)
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(results)
	if err != nil {
		fmt.Fprintf(os.Stderr, "opsrunner: %v\n", err)
		os.Exit(1)
	}
}
