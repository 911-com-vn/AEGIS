package definition

import (
	"context"
	"fmt"
	"regexp"
	"strings"
)

const maxImportDepth = 4

var pinnedGitRefRe = regexp.MustCompile(`^[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+@[0-9a-f]{40}$`)

// ImportFetcher retrieves the files of a pinned shared-component repository.
type ImportFetcher interface {
	FetchPinned(ctx context.Context, source string) (map[string][]byte, error)
}

// ResolveImports resolves imports/<alias>.yaml entries against fetcher and
// returns merged inherited settings blocks. Cycle detection and max depth (4)
// prevent infinite expansion. warp/* hosted aliases and unpinned refs return
// E0410_IMPORT_UNRESOLVED explicitly.
func ResolveImports(ctx context.Context, imports map[string]ImportFile, fetcher ImportFetcher) (map[string]map[string]any, []Diagnostic) {
	resolved := map[string]map[string]any{}
	var diags []Diagnostic
	visiting := map[string]bool{}

	var visit func(alias string, imp ImportFile, depth int)
	visit = func(alias string, imp ImportFile, depth int) {
		if depth > maxImportDepth {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("import depth exceeds max %d", maxImportDepth)))
			return
		}
		src, _ := imp.Raw["source"].(string)
		src = strings.TrimSpace(src)
		if src == "" {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", "import source is empty"))
			return
		}
		if strings.HasPrefix(src, "warp/") {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("hosted alias %q is unavailable outside Warp", src)))
			return
		}
		if visiting[src] {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("import cycle detected for %q", src)))
			return
		}
		if !pinnedGitRefRe.MatchString(src) {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("import source %q must be pinned to a 40-char commit SHA (owner/repo@<sha>)", src)))
			return
		}
		if fetcher == nil {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("no import fetcher configured for %q", src)))
			return
		}
		visiting[src] = true
		defer delete(visiting, src)

		files, err := fetcher.FetchPinned(ctx, src)
		if err != nil {
			diags = append(diags, newError(ErrImportUnresolved, "imports/"+alias+".yaml", 1, 1, "/source", fmt.Sprintf("failed to fetch %q: %v", src, err)))
			return
		}
		block := map[string]any{}
		for name, raw := range files {
			block[name] = string(raw)
		}
		resolved[alias] = block
	}

	for alias, imp := range imports {
		visit(alias, imp, 0)
	}
	return resolved, diags
}

// MergeExtends deep-merges inherited maps with local overrides (local always wins).
func MergeExtends(base, local map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(local))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range local {
		if bm, okB := out[k].(map[string]any); okB {
			if lm, okL := v.(map[string]any); okL {
				out[k] = MergeExtends(bm, lm)
				continue
			}
		}
		out[k] = v
	}
	return out
}
