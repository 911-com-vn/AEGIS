// tests/lint/cmd/mcp_schema_emit/main.go — emits the F6 MCP tools
// schema to stdout. Used by tests/lint/mcp_schema_clean.sh for S11.
//
// Build & run via:
//   go run ./tests/lint/cmd/mcp_schema_emit > /tmp/mcp_schema.json
package main

import (
	"fmt"

	"github.com/aegis/aegis/internal/router"
)

func main() {
	r := router.NewF6MCPRegistry(router.RunTools{})
	b, err := r.SchemaJSON()
	if err != nil {
		panic(err)
	}
	fmt.Print(string(b))
}
