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

	"github.com/aegis/aegis/internal/decision"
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

// Outcome is what became of one finding: a proposal that is accepted or waits
// for a person, or the reason why it is none.
type Outcome struct {
	Title      string `json:"title"`
	ProposalID string `json:"proposal_id,omitempty"`
	WorkItemID string `json:"work_item_id,omitempty"`
	Waiting    string `json:"waiting,omitempty"`
	Dropped    string `json:"dropped,omitempty"`
}

// Findings turns what a finished scan reported into proposals, and into work
// items as far as the policy of the factory accepts them. output is the recorded output of the scan with the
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
	room, now := maxFindings, in.now()
	source, _ := scan.SourceRef["automation_name"].(string)

	// Optional batch false-positive triage via Gemini Decision 2 (~170ms, 1 call).
	var triaged []decision.FindingTriageOutcome
	var triagedOK bool
	if in.Decision != nil && in.Decision.Enabled() && len(found) > 0 {
		cands := make([]decision.FindingCandidate, 0, min(len(found), maxReported))
		for i, r := range found {
			if i == maxReported {
				break
			}
			var tmp Finding
			if json.Unmarshal(r, &tmp) == nil {
				cands = append(cands, decision.FindingCandidate{
					Title: strings.Join(strings.Fields(tmp.Title), " "),
					Body:  strings.TrimSpace(tmp.Body),
					Files: tmp.Files,
				})
			} else {
				cands = append(cands, decision.FindingCandidate{})
			}
		}
		triaged, triagedOK = in.Decision.TriageSecurityFindings(ctx, false, cands, nil, 0.90)
	}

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
		if triagedOK && i < len(triaged) && triaged[i].DropAsFalsePos {
			drop(fmt.Sprintf("triaged as false positive by %s (confidence=%.2f)", in.Decision.Model(), triaged[i].Confidence))
			continue
		}
		slices.Sort(x.Files)
		// Include normalized finding title alongside stage+files so distinct
		// vulnerabilities in the same file are not collapsed into one proposal.
		sum := sha256.Sum256([]byte(x.Stage + "\x00" + strings.Join(x.Files, "\x00") + "\x00" + strings.ToLower(x.Title)))
		origin := "scan:" + hex.EncodeToString(sum[:8])
		last, err := in.Store.Newest(ctx, f.ID, origin)
		if err != nil {
			return outcomes, errors.Join(append(errs, err)...)
		}
		// Whatever became of it, the same place is left alone for a while.
		if last != nil && now.Sub(last.CreatedAt) < quietPeriod {
			drop("these files were already reported in the last 7 days")
			continue
		}
		p := Proposal{
			WorkspaceID: f.WorkspaceID, FactoryID: f.ID, Origin: origin, Source: source, ScanItemID: scan.ID, Repo: f.Repo, Stage: x.Stage,
			Title: cut(x.Title, 190), Body: cut(x.Body, 8000), Files: x.Files, Evidence: evidence, Risk: riskOf(x.Files),
		}
		auto := settings.Acceptance != nil && settings.Acceptance.WaitsFor(p.Source, p.Files, p.Risk, 0, now) == ""
		// The cap on pull requests holds back what would start; what a person
		// decides later costs nothing until then.
		if room <= 0 || (auto && open >= settings.MaxOpenPRs) {
			drop("the limit of new work or open pull requests is reached")
			continue
		}
		p, why, err = in.Store.Propose(ctx, p, in.Items)
		if err != nil {
			errs = append(errs, err)
			drop("the proposal could not be recorded")
			continue
		}
		if why != "" {
			drop(why)
			continue
		}
		room--
		if p.WorkItemID != "" {
			open++ // it is going to need one
			in.audit(ctx, p)
		}
		outcomes = append(outcomes, Outcome{Title: p.Title, ProposalID: p.ID, WorkItemID: p.WorkItemID, Waiting: p.WaitingFor})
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
