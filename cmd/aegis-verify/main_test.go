package main

import (
	"reflect"
	"strings"
	"testing"
)

func TestParseCgroupQuotas(t *testing.T) {
	if n, ok := parseCgroupV2Quota("350000 100000\n", 16); !ok || n != 4 {
		t.Fatalf("expected cgroup v2 350000/100000 -> 4, got (%d, %v)", n, ok)
	}
	if n, ok := parseCgroupV2Quota("max 100000\n", 16); ok || n != 0 {
		t.Fatalf("expected max quota -> false, got (%d, %v)", n, ok)
	}
	if n, ok := parseCgroupV2Quota("2000000 100000\n", 8); !ok || n != 8 {
		t.Fatalf("expected clamp to hostCPUs=8, got (%d, %v)", n, ok)
	}
	if n, ok := parseCgroupV1Quota("400000", "100000", 16); !ok || n != 4 {
		t.Fatalf("expected cgroup v1 400000/100000 -> 4, got (%d, %v)", n, ok)
	}
	if _, ok := parseCgroupV1Quota("-1", "100000", 16); ok {
		t.Fatal("expected unlimited v1 quota (-1) to return false")
	}
}

func TestClassifyRiskEntriesMatchesRiskPy(t *testing.T) {
	// Empty diff -> low
	r := classifyRiskEntries(nil, 400)
	if r.RiskLevel != "low" || r.Reasons[0] != "empty_diff" {
		t.Fatalf("empty diff: got %+v", r)
	}
	// Docs only -> low
	r = classifyRiskEntries([]numstatEntry{{Path: "README.md", Added: 10, Deleted: 2}}, 400)
	if r.RiskLevel != "low" || r.Reasons[0] != "docs_or_static_only" {
		t.Fatalf("docs only: got %+v", r)
	}
	// Standard code change -> medium
	r = classifyRiskEntries([]numstatEntry{{Path: "internal/router/foo.go", Added: 20, Deleted: 5}}, 400)
	if r.RiskLevel != "medium" {
		t.Fatalf("standard change: got %+v", r)
	}
	// Sensitive path -> high
	r = classifyRiskEntries([]numstatEntry{{Path: "internal/auth/oidc.go", Added: 2, Deleted: 1}}, 400)
	if r.RiskLevel != "high" || !strings.Contains(strings.Join(r.Reasons, ","), "sensitive_paths:") {
		t.Fatalf("sensitive path: got %+v", r)
	}
	// Verifier tampering -> high
	r = classifyRiskEntries([]numstatEntry{{Path: "cmd/aegis-verify/risk.go", Added: 1, Deleted: 0}}, 400)
	if r.RiskLevel != "high" {
		t.Fatalf("verifier path should be high: got %+v", r)
	}
	// Deleted test lines -> high
	r = classifyRiskEntries([]numstatEntry{{Path: "internal/router/foo_test.go", Added: 10, Deleted: 3}}, 400)
	if r.RiskLevel != "high" || r.DeletedTestLines != 3 {
		t.Fatalf("deleted test lines: got %+v", r)
	}
	// Exceeds 400 lines -> high
	r = classifyRiskEntries([]numstatEntry{{Path: "internal/router/foo.go", Added: 350, Deleted: 60}}, 400)
	if r.RiskLevel != "high" || r.TotalLines != 410 {
		t.Fatalf("exceeds limit: got %+v", r)
	}
}

func TestValidateGitRef(t *testing.T) {
	if _, err := validateGitRef("origin/main"); err != nil {
		t.Fatalf("valid ref failed: %v", err)
	}
	for _, bad := range []string{"", "--exec=evil", "a..b", "ref;rm -rf /", "has space"} {
		if _, err := validateGitRef(bad); err == nil {
			t.Fatalf("expected unsafe ref %q to fail", bad)
		}
	}
}

func TestPlanAffected(t *testing.T) {
	p := planAffected([]string{
		"internal/router/artifact_comments_chat_routes.go",
		"cmd/gatewayd/wire_comments_chat.go",
	})
	if p.GoAll || p.NodeAll || p.ConsoleAll || len(p.NodeFiles) != 0 || len(p.ConsoleFiles) != 0 {
		t.Fatalf("unexpected non-go triggers: %+v", p)
	}
	wantDirs := []string{"./cmd/gatewayd", "./internal/router"}
	if !reflect.DeepEqual(p.GoDirs, wantDirs) {
		t.Fatalf("GoDirs=%v, want %v", p.GoDirs, wantDirs)
	}

	pDocs := planAffected([]string{"README.md", "docs/foo.md"})
	if !pDocs.Empty() {
		t.Fatalf("docs-only should be empty plan, got %+v", pDocs)
	}

	pMod := planAffected([]string{"go.mod"})
	if !pMod.GoAll {
		t.Fatalf("go.mod should trigger GoAll, got %+v", pMod)
	}
}

func TestComputeReverseAffectedGoPkgs(t *testing.T) {
	mod := "github.com/aegis/aegis"
	listOut := strings.Join([]string{
		mod + "/internal/router|fmt," + mod + "/internal/auth||",
		mod + "/cmd/gatewayd|" + mod + "/internal/router||",
		mod + "/internal/unrelated|fmt||",
		mod + "/tests/integration|fmt|" + mod + "/internal/router|",
	}, "\n")
	changed := map[string]struct{}{mod + "/internal/router": {}}
	got := computeReverseAffectedGoPkgs(listOut, mod, changed)
	want := []string{"./cmd/gatewayd", "./internal/router", "./tests/integration"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}
