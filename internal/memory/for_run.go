package memory

import (
	"context"
	"slices"
	"strings"
)

// ForRun returns the block for the prompt of a run, and marks its entries used.
// It holds what an admin approved for the workspace and the factory, and the
// memory of req.UserID, who must be the verified person that started the run.
// The notes that agents keep for themselves are not in it.
func ForRun(ctx context.Context, st Store, req HydrateRequest) (string, error) {
	req.AgentID = ""
	entries, err := st.ListForHydration(ctx, req.WorkspaceID, req.FactoryID, "", req.UserID)
	if err != nil || len(entries) == 0 {
		return "", err
	}
	entries = slices.DeleteFunc(entries, func(e MemoryEntry) bool { return e.Shared() && e.ApprovedBy == "" })
	for i := range entries {
		// One line each, so that no entry looks like another part of the prompt.
		entries[i].Title = strings.Join(strings.Fields(entries[i].Title), " ")
		entries[i].Content = strings.Join(strings.Fields(entries[i].Content), " ")
	}
	bindings, err := st.ListBindings(ctx, req.WorkspaceID)
	if err != nil {
		return "", err
	}
	res := BuildPreRunMemoryBlock(entries, ResolveBinding(bindings, req.WorkspaceID, req.FactoryID, ""), req)
	ids := make([]string, 0, len(res.IncludedEntries))
	for _, e := range res.IncludedEntries {
		ids = append(ids, e.ID)
	}
	return res.PromptBlock, st.TouchEntries(ctx, req.WorkspaceID, ids)
}
