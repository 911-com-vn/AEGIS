package intake

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/factory/fence"
	"github.com/aegis/aegis/internal/factory/workitem"
)

const (
	maxFindings = 3  // that become work, of one scan
	maxReported = 10 // that are looked at; the node checks no more
	maxQuotes   = 5  // of one finding, likewise
)

// Finding is one thing that a scan of the repository proposes to change.
type Finding struct {
	Title string   `json:"title"`
	Body  string   `json:"body"`
	Files []string `json:"files"`
	// Evidence is what the scan read. The line it names is only a hint to the
	// node, which finds the place itself.
	Evidence []struct {
		Path  string `json:"path"`
		Quote string `json:"quote"`
	} `json:"evidence"`
	// Stage is where the work starts, for a blueprint with more than one entry.
	Stage string `json:"stage"`
}

// Outcome is what became of one finding: a work item, or the reason why not.
type Outcome struct {
	Title      string `json:"title"`
	WorkItemID string `json:"work_item_id,omitempty"`
	Dropped    string `json:"dropped,omitempty"`
}

// Findings turns what a finished scan reported into work items, within the same
// limits as other work. output is the recorded output of the scan with the
// node's check of the quotes, and stages lists where such work may start.
func (in *Intake) Findings(ctx context.Context, f Factory, scan workitem.WorkItem, output map[string]any, stages []string) ([]Outcome, error) {
	outputs, _ := output["outputs"].(map[string]any)
	raw, err := json.Marshal(outputs["findings"])
	if err != nil {
		return nil, err
	}
	var found []json.RawMessage
	if err := json.Unmarshal(raw, &found); err != nil {
		return []Outcome{{Dropped: "the findings are not a list"}}, nil
	}
	settings, err := in.Store.Settings(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	open, err := in.Store.OpenPRs(ctx, f.ID)
	if err != nil {
		return nil, err
	}
	checked := workitem.EvidenceOf(output)
	room := min(maxFindings, settings.MaxOpenPRs-open)
	var outcomes []Outcome
	var errs []error
	for i, raw := range found {
		if i == maxReported {
			outcomes = append(outcomes, Outcome{Dropped: fmt.Sprintf("%d more findings were not read", len(found)-i)})
			break
		}
		var x Finding
		if json.Unmarshal(raw, &x) != nil {
			outcomes = append(outcomes, Outcome{Dropped: "not an object of {title, body, files, evidence, stage}"})
			continue
		}
		x.Title, x.Body = strings.Join(strings.Fields(x.Title), " "), strings.TrimSpace(x.Body)
		drop := func(why string) { outcomes = append(outcomes, Outcome{Title: cut(x.Title, 190), Dropped: why}) }
		switch {
		case x.Title == "" || x.Body == "" || len(x.Files) == 0:
			drop("a title, a body or files are missing")
			continue
		case !slices.Contains(stages, x.Stage):
			drop(fmt.Sprintf("work cannot start at stage %q", cut(x.Stage, 60)))
			continue
		}
		evidence, why := proven(x, checked)
		if why != "" {
			drop(why)
			continue
		}
		slices.Sort(x.Files)
		sum := sha256.Sum256([]byte(x.Stage + "\x00" + strings.Join(x.Files, "\x00")))
		origin := "scan:" + hex.EncodeToString(sum[:8])
		last, err := in.Store.Newest(ctx, f.ID, origin)
		if err != nil {
			return outcomes, errors.Join(append(errs, err)...)
		}
		// Whatever became of it, the same place is left alone for a while.
		if last != nil && in.now().Sub(last.CreatedAt) < quietPeriod {
			drop("these files were already reported in the last 7 days")
			continue
		}
		if room <= 0 {
			drop("the limit of new work or open pull requests is reached")
			continue
		}
		wi, created, err := in.Items.Create(ctx, workitem.CreateInput{
			FactoryID: f.ID, WorkspaceID: f.WorkspaceID, Source: "automation", CreatedBy: createdBy, ActorType: "system",
			Title: cut(x.Title, 190), StartStage: x.Stage, IdempotencyKey: origin + ":" + scan.ID,
			Body: "A scan of this repository found the following. The quotes in it were compared with the repository; what the scan concludes from them was not. Check that it is true before you change anything; if it is not, change nothing and say so.\n\n" +
				fence.Wrap("the finding", cut(x.Body, 8000)+"\n\nFiles: "+strings.Join(x.Files, ", ")+"\n\n"+evidence),
			SourceRef: map[string]any{"origin": origin, "repo": f.Repo, "scan": scan.ID},
		})
		if err != nil {
			errs = append(errs, err)
			drop("the work item could not be created")
			continue
		}
		if created {
			room--
		}
		outcomes = append(outcomes, Outcome{Title: cut(x.Title, 190), WorkItemID: wi.ID})
	}
	return outcomes, errors.Join(errs...)
}

// proven returns the quotes of a finding that the node found in the scanned
// commit, as text, or the reason why the finding does not count.
func proven(x Finding, checked *workitem.SourceEvidence) (text, why string) {
	switch {
	case len(x.Evidence) == 0:
		return "", "it has no evidence"
	case checked == nil:
		return "", "the node did not check the evidence"
	case checked.Error != "":
		return "", "the node could not check the evidence: " + checked.Error
	}
	results := map[string]workitem.QuoteCheck{}
	for _, c := range checked.Checks {
		results[c.ID] = c
	}
	files := slices.Clone(checked.Files)
	var out strings.Builder
	fmt.Fprintf(&out, "Evidence, as it is at commit %s:\n", checked.Commit)
	var refused []string
	proof := 0
	for _, e := range x.Evidence {
		c, ok := results[workitem.QuoteID(e.Path, e.Quote)]
		if !ok || c.Reason != "" || c.Path != e.Path {
			refused = append(refused, fmt.Sprintf("%s: %s", cut(e.Path, 200), cmp.Or(c.Reason, "the node did not check this quote")))
			continue
		}
		proof++
		files = append(files, c.Path)
		fmt.Fprintf(&out, "\n%s:%d (sha256 of the file: %s)\n    %s\n", c.Path, c.Line, c.SHA256, strings.ReplaceAll(strings.Trim(e.Quote, "\r\n"), "\n", "\n    "))
		// The rest adds nothing to a finding that is already proven.
		if proof == maxQuotes {
			break
		}
	}
	if proof == 0 {
		return "", cut("no evidence holds: "+strings.Join(refused, "; "), 1000)
	}
	for _, p := range x.Files {
		if !slices.Contains(files, p) {
			return "", fmt.Sprintf("the file %q does not exist at the scanned commit", cut(p, 200))
		}
	}
	return out.String(), ""
}
