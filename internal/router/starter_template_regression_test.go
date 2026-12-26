package router

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/aegis/aegis/internal/automation"
	"github.com/aegis/aegis/internal/factory/definition"
)

func extractTSConstants(t *testing.T) map[string]string {
	t.Helper()
	tsPath := filepath.Join("..", "..", "admin-console", "src", "lib", "factoryTemplates.ts")
	raw, err := os.ReadFile(tsPath)
	if err != nil {
		t.Fatalf("read factoryTemplates.ts: %v", err)
	}
	src := strings.ReplaceAll(string(raw), "\r\n", "\n")

	re := regexp.MustCompile("(?s)const\\s+([A-Z0-9_]+)\\s*=\\s*`(.*?)`;")
	matches := re.FindAllStringSubmatch(src, -1)
	if len(matches) == 0 {
		t.Fatalf("no template constants found in %s", tsPath)
	}
	out := make(map[string]string, len(matches))
	for _, m := range matches {
		name := m[1]
		val := strings.ReplaceAll(m[2], "\\`", "`")
		out[name] = val
	}
	return out
}

func validateStarterTreeInGo(t *testing.T, label string, files []definition.File, expectAutomations int) {
	t.Helper()
	tree, parseDiags := definition.Parse(files)
	if tree == nil {
		t.Fatalf("%s: definition.Parse returned nil tree; diags=%+v", label, parseDiags)
	}
	for _, d := range parseDiags {
		if d.Severity == "error" {
			t.Errorf("%s: definition.Parse error: %+v", label, d)
		}
	}

	fsys := fstest.MapFS{}
	for _, f := range files {
		fsys[f.Path] = &fstest.MapFile{Data: []byte(f.Content)}
	}
	res, valDiags := definition.Validate(fsys, definition.Options{WorkspaceID: "ws_default"})
	if !res.OK || len(valDiags) > 0 {
		t.Errorf("%s: expected res.OK=true and 0 diagnostics, got OK=%v diags=%+v", label, res.OK, valDiags)
	}

	matStore := newM0MemoryMaterializeStore()
	snap := definition.Snapshot{
		ID:          "fdef_0123456789ABCDEFGHJKMNPQRS",
		FactoryID:   "fac_0123456789ABCDEFGHJKMNPQRS",
		WorkspaceID: "ws_default",
		AppliedBy:   "usr_test",
		Files:       files,
	}
	for _, f := range files {
		if strings.HasPrefix(f.Path, "automations/") && strings.HasSuffix(f.Path, "/automation.md") {
			def, err := automation.ParseAutomationDefinition(f.Content)
			if err != nil {
				t.Errorf("%s: ParseAutomationDefinition(%s): %v", label, f.Path, err)
				continue
			}
			def.Name = "nightly"
			if err := automation.ValidateAutomation(def); err != nil {
				t.Errorf("%s: ValidateAutomation(%s): %v", label, f.Path, err)
			}
		}
	}
	n, err := automation.MaterializeSnapshot(context.Background(), matStore, snap)
	if err != nil {
		t.Errorf("%s: MaterializeSnapshot: %v", label, err)
	}
	if n != expectAutomations {
		t.Errorf("%s: expected %d materialized automations, got %d", label, expectAutomations, n)
	}
}

func TestStarterTemplatesAgainstGoValidators(t *testing.T) {
	consts := extractTSConstants(t)

	need := func(k string) string {
		v, ok := consts[k]
		if !ok {
			t.Fatalf("missing constant %s in factoryTemplates.ts", k)
		}
		return v
	}

	standardFiles := []definition.File{
		{Path: "factory.yaml", Content: need("STANDARD_FACTORY_YAML")},
		{Path: "workers/foreman/worker.md", Content: need("FOREMAN_WORKER_MD")},
		{Path: "workers/impl/worker.md", Content: need("IMPL_WORKER_MD")},
		{Path: "workers/reviewer/worker.md", Content: need("REVIEWER_WORKER_MD")},
		{Path: "stages/spec.md", Content: need("STAGE_SPEC_MD")},
		{Path: "stages/implement.md", Content: need("STAGE_IMPLEMENT_MD")},
		{Path: "stages/review.md", Content: need("STAGE_REVIEW_MD")},
		{Path: "runners/linux.yaml", Content: need("RUNNER_LINUX_YAML")},
		{Path: "scorers/quality/scorer.md", Content: need("SCORER_QUALITY_MD")},
		{Path: "benchmarks/regression/suite.yaml", Content: need("BENCHMARK_SUITE_YAML")},
		{Path: "benchmarks/regression/tasks/smoke-check.yaml", Content: need("BENCHMARK_TASK_YAML")},
		{Path: "automations/nightly/automation.md", Content: need("AUTOMATION_NIGHTLY_MD")},
		{Path: "self-improvement/agent.md", Content: need("SELF_IMPROVEMENT_AGENT_MD")},
	}

	minimalFiles := []definition.File{
		{Path: "factory.yaml", Content: need("MINIMAL_FACTORY_YAML")},
		{Path: "workers/foreman/worker.md", Content: need("MINIMAL_FOREMAN_WORKER_MD")},
	}

	validateStarterTreeInGo(t, "STARTER_STANDARD_FILES", standardFiles, 1)
	validateStarterTreeInGo(t, "STARTER_MINIMAL_FILES", minimalFiles, 0)
}

func TestBuildStarterFilesSanitizationAgainstGoValidators(t *testing.T) {
	adminDir := filepath.Join("..", "..", "admin-console")
	esbuildBin := filepath.Join(adminDir, "node_modules", ".bin", "esbuild")
	if runtime.GOOS == "windows" {
		esbuildBin += ".cmd"
	}
	if _, err := os.Stat(esbuildBin); err != nil {
		t.Skipf("skipping JS differential check (esbuild not installed at %s)", esbuildBin)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("skipping JS differential check (node not found)")
	}

	tmpDir := t.TempDir()
	entryPath := filepath.Join(tmpDir, "extract.ts")
	outMJS := filepath.Join(tmpDir, "extract.mjs")

	srcDirAbs, err := filepath.Abs(filepath.Join(adminDir, "src"))
	if err != nil {
		t.Fatal(err)
	}

	script := `import { buildStarterFiles } from '~/lib/factoryTemplates';
const cases = {
  vi_standard: buildStarterFiles('standard', 'Nhà máy Số 1!', 'my-org', 'my-repo'),
  colon_minimal: buildStarterFiles('minimal', 'A: B #1', 'org-2', 'repo_2'),
  blank_standard: buildStarterFiles('standard', '   ', '', ''),
  injected_owner_repo: buildStarterFiles('standard', 'Line1\nLine2: injected', 'owner: bad', 'repo\nbad'),
  spaces_owner_repo: buildStarterFiles('standard', 'Test', 'my org', 'my repo'),
  dots_owner_repo: buildStarterFiles('standard', 'Dots', '...', '..'),
};
console.log(JSON.stringify(cases));
`
	if err := os.WriteFile(entryPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}

	buildCmd := exec.Command(
		esbuildBin,
		entryPath,
		"--bundle",
		"--platform=node",
		"--format=esm",
		"--alias:~="+filepath.ToSlash(srcDirAbs),
		"--outfile="+outMJS,
	)
	if out, err := buildCmd.CombinedOutput(); err != nil {
		t.Fatalf("esbuild failed: %v\n%s", err, out)
	}

	nodeCmd := exec.Command("node", outMJS)
	rawJSON, err := nodeCmd.Output()
	if err != nil {
		t.Fatalf("node execution failed: %v", err)
	}

	var parsed map[string][]definition.File
	if err := json.Unmarshal(rawJSON, &parsed); err != nil {
		t.Fatalf("unmarshal extracted buildStarterFiles JSON: %v", err)
	}

	for name, files := range parsed {
		expAuto := 1
		if strings.Contains(name, "minimal") {
			expAuto = 0
		}
		validateStarterTreeInGo(t, "buildStarterFiles:"+name, files, expAuto)
	}
}
