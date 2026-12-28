package workitem

import (
	"regexp"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
)

var workspaceRef = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// svcWorkspace tells the node which repository to check out for a run and how
// to set it up. Nil when the factory declares no repository.
//
// The repository is the one the work item came from (source_ref.repo) when the
// factory declares it, else the factory's first. A work item cannot name any
// other.
func svcWorkspace(wi WorkItem, tree *definition.Tree, worker string) map[string]any {
	if tree == nil || len(tree.Factory.Repositories) == 0 {
		return nil
	}
	repo := tree.Factory.Repositories[0].Owner + "/" + tree.Factory.Repositories[0].Name
	ref := ""
	if want, _ := wi.SourceRef["repo"].(string); want != "" {
		for _, r := range tree.Factory.Repositories {
			if full := r.Owner + "/" + r.Name; strings.EqualFold(full, want) {
				repo = full
				if sha, _ := wi.SourceRef["ref"].(string); workspaceRef.MatchString(sha) {
					ref = sha
				}
			}
		}
	}
	out := map[string]any{"work_item_id": wi.ID, "repository": repo}
	if ref != "" {
		out["ref"] = ref
	}
	if wi.Source == "benchmark" {
		// Later commits hold the solution.
		out["without_later_commits"] = true
	}
	runner := ""
	if w, ok := tree.Workers[worker]; ok {
		runner = w.Runner
	}
	if runner == "" && tree.Factory.WorkerDefaults != nil {
		runner = tree.Factory.WorkerDefaults.Runner
	}
	if r, ok := tree.Runners[runner]; ok && len(r.SetupCommands) > 0 {
		out["setup_commands"] = r.SetupCommands
	}
	return out
}
