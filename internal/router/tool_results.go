package router

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"time"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"

	"github.com/aegis/aegis/internal/auth"
	"github.com/aegis/aegis/internal/cluster"
	"github.com/aegis/aegis/internal/runlog"
)

// ToolResultDeps is where results that are too long to give whole are kept.
type ToolResultDeps struct {
	Results *runlog.Results
	Events  *runlog.Events
	Runs    cluster.RunStore
}

// shorten returns a result as it is, or, if it is too long, keeps it and
// returns its start and end. It never fails: what could not be kept is said.
func (r *MCPRegistry) shorten(ctx context.Context, p auth.Principal, tool string, args json.RawMessage, text string) string {
	total := utf8.RuneCountInString(text)
	if total <= ToolOutputMaxChars {
		return text
	}
	id, err := r.keepResult(ctx, p, tool, args, text)
	head, tail := runlog.Preview(text)
	note := fmt.Sprintf("The whole result is kept for some days as %s: read it with aegis_read_result, search it with aegis_search_result.", id)
	if err != nil {
		why := "storing it failed"
		if errors.Is(err, runlog.ErrTooLarge) || errors.Is(err, runlog.ErrQuotaFull) {
			why = err.Error()
		} else {
			log.Printf("router: result of %s not kept: %v", tool, err)
		}
		note = fmt.Sprintf("The part left out is NOT kept, because %s. Ask for less: narrow the query or read it in pages.", why)
	}
	return fmt.Sprintf("%s\n… (%d characters left out) …\n%s\n[AEGIS: only the start and the end of %d characters, %d bytes. %s]",
		head, total-utf8.RuneCountInString(head)-utf8.RuneCountInString(tail), tail, total, len(text), note)
}

func (r *MCPRegistry) keepResult(ctx context.Context, p auth.Principal, tool string, args json.RawMessage, text string) (string, error) {
	d := r.results
	if d.Results == nil {
		return "", errors.New("no database")
	}
	ws := ""
	if len(p.Workspaces) > 0 {
		ws = p.Workspaces[0]
	}
	if p.RunID != "" {
		rec, ok := d.Runs.Record(p.RunID)
		if !ok {
			return "", errors.New("the run is unknown")
		}
		ws = rec.WorkspaceID
	} else {
		var a struct {
			WorkspaceID string `json:"workspace_id"`
		}
		if json.Unmarshal(args, &a) == nil && a.WorkspaceID != "" {
			ws = a.WorkspaceID // sanitizeMCPArgs has checked it
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return d.Results.Save(ctx, runlog.Result{WorkspaceID: ws, RunID: p.RunID, PrincipalID: p.ID, Tool: tool, Content: text}, args)
}

// RegisterToolResultTools keeps long results from now on, and adds the tools
// that read them and the original events of the caller's own work.
func RegisterToolResultTools(reg *MCPRegistry, d ToolResultDeps) {
	if reg == nil || d.Results == nil || d.Events == nil || d.Runs == nil {
		return
	}
	reg.results = d
	busy := make(chan struct{}, 4) // searches at one time
	add := func(name, desc, schema string, h func(context.Context, auth.Principal, []string, json.RawMessage) (any, error)) {
		reg.bounded[name] = true
		reg.Register(MCPTool{Name: name, Description: desc, InputSchema: rawSchema(schema)}, func(ctx context.Context, raw json.RawMessage) (any, error) {
			p, ok := auth.PrincipalFromContext(ctx)
			if !ok || p.ID == "" {
				return nil, errMCPNotFound
			}
			// A run may read what it and the runs above it were given.
			var line []string
			if p.RunID != "" {
				recs, ok := cluster.Lineage(d.Runs, p.RunID)
				if !ok {
					return nil, errMCPNotFound
				}
				for _, r := range recs {
					line = append(line, r.RunID)
				}
			}
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			select {
			case busy <- struct{}{}:
				defer func() { <-busy }()
			case <-ctx.Done():
				return nil, mcpFail(fiber.StatusServiceUnavailable, "too many searches at the moment, try again")
			}
			out, err := h(ctx, p, line, raw)
			var known *mcpToolError
			switch {
			case err == nil || errors.As(err, &known) || errors.Is(err, errMCPNotFound):
				return out, err
			case errors.Is(err, runlog.ErrNotFound), errors.Is(err, runlog.ErrUnknownRun):
				return nil, mcpFail(fiber.StatusNotFound, err.Error())
			case errors.Is(err, runlog.ErrBlind):
				return nil, mcpFail(fiber.StatusForbidden, err.Error())
			case errors.Is(err, runlog.ErrPosition), errors.Is(err, runlog.ErrPattern), errors.Is(err, runlog.ErrTooHeavy):
				return nil, mcpFail(fiber.StatusBadRequest, err.Error())
			}
			log.Printf("router: %s: %v", name, err)
			return nil, mcpFail(fiber.StatusServiceUnavailable, "the store is not available")
		}, false)
	}
	add("aegis_read_result", "Read a long tool result that was kept whole, by its result_id. Start at line 1, then pass next_line and next_char back until eof. Read only",
		`{"type":"object","properties":{"result_id":{"type":"string"},`+
			`"line":{"type":"integer","minimum":1,"default":1},`+
			`"char":{"type":"integer","minimum":0,"default":0,"description":"Where to start in the line, for a very long one"},`+
			`"lines":{"type":"integer","minimum":1,"maximum":400,"default":400,"description":"A page also ends after 16000 characters"}},"required":["result_id"]}`,
		func(ctx context.Context, p auth.Principal, line []string, raw json.RawMessage) (any, error) {
			a := struct {
				ResultID          string `json:"result_id"`
				Line, Char, Lines int
			}{Line: 1}
			if err := mcpArgs(raw, &a); err != nil {
				return nil, err
			}
			text, err := d.Results.Load(ctx, a.ResultID, p.Workspaces, line, p.ID)
			if err != nil {
				return nil, err
			}
			return runlogPage(runlog.ReadPage(text, a.Line, a.Char, a.Lines))
		})
	add("aegis_search_result", "Search a long tool result that was kept whole, by its result_id. At most 20 matches, each with its line and char for aegis_read_result. Read only",
		`{"type":"object","properties":{"result_id":{"type":"string"},`+runlogSearchSchema+`},"required":["result_id","pattern"]}`,
		func(ctx context.Context, p auth.Principal, line []string, raw json.RawMessage) (any, error) {
			a, re, err := searchArgs(raw)
			if err != nil {
				return nil, err
			}
			text, err := d.Results.Load(ctx, a.ResultID, p.Workspaces, line, p.ID)
			if err != nil {
				return nil, err
			}
			found, more, err := runlog.Search(ctx, text, re, a.FromLine, a.Context, runlog.MaxMatches)
			if err != nil {
				return nil, err
			}
			if found == nil {
				found = []runlog.Match{}
			}
			return fiber.Map{"matches": found, "more": more}, nil
		})
	add("aegis_search_history", "Search the original events and messages of your own work item, or of your own run and its relatives: for a value that a summary has lost. At most 20 matches, newest run first. Read only",
		`{"type":"object","properties":{`+runlogSearchSchema+`,"run_id":{"type":"string","description":"Only this run; needed for from_line"}},"required":["pattern"]}`,
		func(ctx context.Context, p auth.Principal, line []string, raw json.RawMessage) (any, error) {
			if len(line) == 0 {
				return nil, mcpFail(fiber.StatusForbidden, "only for an agent inside a run")
			}
			a, re, err := searchArgs(raw)
			if err != nil {
				return nil, err
			}
			return d.Events.SearchHistory(ctx, line, re, a.RunID, a.FromLine, a.Context)
		})
}

const runlogSearchSchema = `"pattern":{"type":"string","description":"RE2 expression, matched within one line; (?i) ignores case"},` +
	`"context":{"type":"integer","minimum":0,"maximum":5,"default":1,"description":"Lines before and after a match"},` +
	`"from_line":{"type":"integer","minimum":1,"default":1}`

type runlogSearchArgs struct {
	ResultID string `json:"result_id"`
	RunID    string `json:"run_id"`
	Pattern  string `json:"pattern"`
	Context  int    `json:"context"`
	FromLine int    `json:"from_line"`
}

func searchArgs(raw json.RawMessage) (runlogSearchArgs, runlog.Pattern, error) {
	a := runlogSearchArgs{Context: 1, FromLine: 1}
	if err := mcpArgs(raw, &a); err != nil {
		return a, runlog.Pattern{}, err
	}
	re, err := runlog.Compile(a.Pattern)
	return a, re, err
}

func runlogPage(p runlog.Page, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return p, nil
}
