package intake

import (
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

const maxFindings = 3 // of one scan

// Finding is one thing that a scan of the repository proposes to change.
type Finding struct {
	Title string   `json:"title"`
	Body  string   `json:"body"`
	Files []string `json:"files"`
	// Stage is where the work starts, for a blueprint with more than one entry.
	Stage string `json:"stage"`
}

// Findings turns what a finished scan reported into work items, within the same
// limits as other work. stages lists where such work may start.
func (in *Intake) Findings(ctx context.Context, f Factory, scan workitem.WorkItem, outputs map[string]any, stages []string) error {
	raw, err := json.Marshal(outputs["findings"])
	if err != nil {
		return err
	}
	var found []Finding
	if err := json.Unmarshal(raw, &found); err != nil {
		return fmt.Errorf("the findings of %s are not a list of {title, body, files, stage}: %w", scan.ID, err)
	}
	settings, err := in.Store.Settings(ctx, f.ID)
	if err != nil {
		return err
	}
	open, err := in.Store.OpenPRs(ctx, f.ID)
	if err != nil {
		return err
	}
	room := min(maxFindings, settings.MaxOpenPRs-open)
	var errs []error
	for _, x := range found {
		x.Title, x.Body = strings.Join(strings.Fields(x.Title), " "), strings.TrimSpace(x.Body)
		if room <= 0 {
			break
		}
		if x.Title == "" || x.Body == "" || len(x.Files) == 0 || !slices.Contains(stages, x.Stage) {
			continue
		}
		slices.Sort(x.Files)
		sum := sha256.Sum256([]byte(x.Stage + "\x00" + strings.Join(x.Files, "\x00")))
		origin := "scan:" + hex.EncodeToString(sum[:8])
		last, err := in.Store.Newest(ctx, f.ID, origin)
		if err != nil {
			return err
		}
		// Whatever became of it, the same place is left alone for a while.
		if last != nil && in.now().Sub(last.CreatedAt) < quietPeriod {
			continue
		}
		_, created, err := in.Items.Create(ctx, workitem.CreateInput{
			FactoryID: f.ID, WorkspaceID: f.WorkspaceID, Source: "automation", CreatedBy: createdBy, ActorType: "system",
			Title: cut(x.Title, 190), StartStage: x.Stage, IdempotencyKey: origin + ":" + scan.ID,
			Body: "A scan of this repository found the following. Check that it is true before you change anything; if it is not, change nothing and say so.\n\n" +
				fence.Wrap("the finding", cut(x.Body, 8000)+"\n\nFiles: "+strings.Join(x.Files, ", ")),
			SourceRef: map[string]any{"origin": origin, "repo": f.Repo, "scan": scan.ID},
		})
		if errs = append(errs, err); created {
			room--
		}
	}
	return errors.Join(errs...)
}
