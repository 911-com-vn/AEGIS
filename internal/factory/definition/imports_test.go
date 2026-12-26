package definition

import (
	"context"
	"strings"
	"testing"
)

type fakeImportFetcher struct {
	repos map[string]map[string][]byte
}

func (f fakeImportFetcher) FetchPinned(_ context.Context, source string) (map[string][]byte, error) {
	return f.repos[source], nil
}

func TestResolveImportsAndMergeExtends(t *testing.T) {
	sha := strings.Repeat("a", 40)
	fetcher := fakeImportFetcher{
		repos: map[string]map[string][]byte{
			"acme/shared@" + sha: {"exports.yaml": []byte("engine: claude\n")},
		},
	}

	// Valid pinned git import resolves.
	res, diags := ResolveImports(context.Background(), map[string]ImportFile{
		"shared": {Alias: "shared", Raw: map[string]any{"source": "acme/shared@" + sha}},
	}, fetcher)
	if len(diags) != 0 || res["shared"]["exports.yaml"] == "" {
		t.Fatalf("expected clean resolve, got res=%+v diags=%+v", res, diags)
	}

	// warp/* hosted alias and unpinned ref return E0410_IMPORT_UNRESOLVED.
	_, badDiags := ResolveImports(context.Background(), map[string]ImportFile{
		"w": {Alias: "w", Raw: map[string]any{"source": "warp/default"}},
		"u": {Alias: "u", Raw: map[string]any{"source": "acme/shared@main"}},
	}, fetcher)
	if len(badDiags) != 2 || badDiags[0].Code != ErrImportUnresolved || badDiags[1].Code != ErrImportUnresolved {
		t.Fatalf("expected 2 E0410 diagnostics, got %+v", badDiags)
	}

	// Deep merge keeps inherited keys while letting local override.
	merged := MergeExtends(
		map[string]any{"engine": "claude", "limits": map[string]any{"max": 10, "min": 1}},
		map[string]any{"limits": map[string]any{"max": 20}},
	)
	lim := merged["limits"].(map[string]any)
	if merged["engine"] != "claude" || lim["max"] != 20 || lim["min"] != 1 {
		t.Fatalf("unexpected merge result: %+v", merged)
	}
}
