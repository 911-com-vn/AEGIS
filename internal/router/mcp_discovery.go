package router

import (
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"github.com/aegis/aegis/internal/audit"
	"github.com/aegis/aegis/internal/auth"
	"github.com/gofiber/fiber/v3"
)

const (
	maxDiscoveryResults = 10
	maxStrongSchemas    = 3
)

// DiscoveryToolResult is returned by POST /api/v1/mcp/discover/search.
// Only top strong matches include InputSchema (F17-Δ4 #10, adapted from
// OpenBot `docs/architecture/providers.md` built-in tool discovery).
type DiscoveryToolResult struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema,omitempty"`
	Strong      bool            `json:"strong"`
}

func tokenizeQuery(raw string) []string {
	f := func(r rune) bool {
		return r == ' ' || r == '\t' || r == '_' || r == '-' || r == '.' || r == '/'
	}
	parts := strings.FieldsFunc(strings.ToLower(raw), f)
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// SearchMCPTools ranks visible tools by exact match, then word match, with
// stable alphabetical order on ties. Includes InputSchema only for up to 3
// strong matches so prompts stay compact.
func SearchMCPTools(tools []MCPTool, queries []string, limit int) []DiscoveryToolResult {
	if limit <= 0 || limit > maxDiscoveryResults {
		limit = 5
	}
	var querySet []string
	tokenSet := map[string]bool{}
	for _, q := range queries {
		trimmed := strings.ToLower(strings.TrimSpace(q))
		if trimmed == "" {
			continue
		}
		querySet = append(querySet, trimmed)
		for _, tok := range tokenizeQuery(trimmed) {
			tokenSet[tok] = true
		}
	}
	if len(querySet) == 0 {
		return []DiscoveryToolResult{}
	}

	type scored struct {
		tool   MCPTool
		score  int
		strong bool
	}
	var matches []scored
	for _, tool := range tools {
		nameLower := strings.ToLower(tool.Name)
		descLower := strings.ToLower(tool.Description)
		score := 0
		strong := false
		for _, q := range querySet {
			if nameLower == q {
				score += 100
				strong = true
			} else if strings.Contains(nameLower, q) {
				score += 40
			}
		}
		nameTokens := tokenizeQuery(nameLower)
		nameHits := 0
		for _, nt := range nameTokens {
			if tokenSet[nt] {
				score += 15
				nameHits++
			}
		}
		if len(nameTokens) > 0 && nameHits == len(nameTokens) {
			strong = true
		}
		for tok := range tokenSet {
			if strings.Contains(descLower, tok) {
				score += 3
			}
		}
		if score > 0 {
			matches = append(matches, scored{tool: tool, score: score, strong: strong})
		}
	}

	sort.Slice(matches, func(i, j int) bool {
		if matches[i].score != matches[j].score {
			return matches[i].score > matches[j].score
		}
		return matches[i].tool.Name < matches[j].tool.Name
	})

	if len(matches) > limit {
		matches = matches[:limit]
	}
	out := make([]DiscoveryToolResult, 0, len(matches))
	schemasIncluded := 0
	for _, m := range matches {
		res := DiscoveryToolResult{
			Name:        m.tool.Name,
			Description: m.tool.Description,
			Strong:      m.strong,
		}
		if m.strong && schemasIncluded < maxStrongSchemas {
			res.InputSchema = m.tool.InputSchema
			schemasIncluded++
		}
		out = append(out, res)
	}
	return out
}

// DescribeMCPTools returns full definitions for up to 10 exact visible tool
// names (hidden S11 tools are never returned).
func DescribeMCPTools(tools []MCPTool, names []string, limit int) []MCPTool {
	if limit <= 0 || limit > maxDiscoveryResults {
		limit = maxDiscoveryResults
	}
	byName := make(map[string]MCPTool, len(tools))
	for _, t := range tools {
		byName[t.Name] = t
	}
	seen := map[string]bool{}
	out := make([]MCPTool, 0, len(names))
	for _, n := range names {
		n = strings.TrimSpace(n)
		if n == "" || seen[n] {
			continue
		}
		seen[n] = true
		if t, ok := byName[n]; ok {
			out = append(out, t)
			if len(out) >= limit {
				break
			}
		}
	}
	return out
}

// RegisterMCPDiscoveryRoutes mounts authenticated tool discovery endpoints
// over the visible subset of MCPRegistry (S11 hidden tools stay excluded).
func RegisterMCPDiscoveryRoutes(app *fiber.App, idp auth.IdentityProvider, reg *MCPRegistry, ledger audit.Ledger) {
	api := app.Group("/api/v1/mcp/discover", auth.RequireBearerHandler(idp), audit.RecordMiddlewareFor(ledger, authorityChain))

	api.Post("/search", func(c fiber.Ctx) error {
		var body struct {
			Query   string   `json:"query"`
			Queries []string `json:"queries"`
			Limit   int      `json:"limit"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		qs := append([]string{}, body.Queries...)
		if strings.TrimSpace(body.Query) != "" {
			qs = append(qs, body.Query)
		}
		var visible []MCPTool
		if reg != nil {
			visible = reg.ToolsList()
		}
		return c.JSON(fiber.Map{
			"results": SearchMCPTools(visible, qs, body.Limit),
		})
	})

	api.Post("/describe", func(c fiber.Ctx) error {
		var body struct {
			Name  string   `json:"name"`
			Names []string `json:"names"`
		}
		if err := c.Bind().Body(&body); err != nil {
			return c.Status(http.StatusBadRequest).JSON(fiber.Map{"error": "invalid body"})
		}
		names := append([]string{}, body.Names...)
		if strings.TrimSpace(body.Name) != "" {
			names = append(names, body.Name)
		}
		var visible []MCPTool
		if reg != nil {
			visible = reg.ToolsList()
		}
		return c.JSON(fiber.Map{
			"tools": DescribeMCPTools(visible, names, maxDiscoveryResults),
		})
	})
}
