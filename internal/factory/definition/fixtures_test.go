package definition

import (
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
)

// This file wires the QA fixture set under testdata/ into the Go unit tests of this
// package. The fixture contract lives in testdata/README.md; the JSON files it
// references are testdata/cases.json (catalogue) and testdata/expectations.json
// (expectations for the valid trees).
//
// Rules honoured here (see testdata/README.md):
//   - expected.json is the oracle file, not part of the definition: it is excluded
//     from every tree that is handed to the validator.
//   - validate_mode "parse" cases are checked through Parse with the injected files.
//   - options.workspace_id is passed to definition.Options.
//   - runtime_setup.symlink is created at runtime in a throwaway copy of the tree.

const fxTestdataDir = "testdata"

// fxDiag mirrors one entry of expected_diagnostics / expected_diagnostics in
// testdata/expectations.json.
type fxDiag struct {
	Code     string `json:"code"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Column   int    `json:"column"`
	Severity string `json:"severity"`
	Pointer  string `json:"pointer"`
}

// fxInjectedFile is a file that cannot live on disk (unsafe path) and is handed to
// Parse through the inject_files field of a case.
type fxInjectedFile struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

type fxSymlink struct {
	Path   string `json:"path"`
	Target string `json:"target"`
}

type fxRuntimeSetup struct {
	Symlink *fxSymlink `json:"symlink"`
}

// fxCase mirrors one invalid/<CASE>/expected.json.
type fxCase struct {
	Case         string            `json:"case"`
	TargetCode   string            `json:"target_code"`
	Reason       string            `json:"reason"`
	ValidateMode string            `json:"validate_mode"`
	Options      map[string]string `json:"options"`
	InjectFiles  []fxInjectedFile  `json:"inject_files"`
	RuntimeSetup *fxRuntimeSetup   `json:"runtime_setup"`
	Expected     []fxDiag          `json:"expected_diagnostics"`
	Implemented  *bool             `json:"implemented"`
	Notes        string            `json:"notes"`
}

// fxCatalogueEntry mirrors one entry of testdata/cases.json.
type fxCatalogueEntry struct {
	Name          string   `json:"name"`
	TargetCode    string   `json:"target_code"`
	ExpectedJSON  string   `json:"expected_json"`
	ExpectedCodes []string `json:"expected_codes"`
	TargetReported bool    `json:"target_reported"`
}

type fxValidTree struct {
	SHA256              string   `json:"sha256"`
	OK                  bool     `json:"ok"`
	ExpectedDiagnostics []fxDiag `json:"expected_diagnostics"`
}

type fxExpectations struct {
	ValidatorVersion string                   `json:"validator_version"`
	SchemaVersion    string                   `json:"schema_version"`
	Valid            map[string]fxValidTree  `json:"valid"`
}

func fxReadJSON(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatalf("decode %s: %v", path, err)
	}
}

// fxCopyTree copies a fixture tree into a throwaway directory, skipping the oracle
// file expected.json so that the validator never sees it (it would otherwise raise
// W0301_UNKNOWN_PATH for a path outside the Open Factory Spec layout).
func fxCopyTree(t *testing.T, src string) string {
	t.Helper()
	dst := t.TempDir()
	err := filepath.WalkDir(src, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		if d.Name() == "expected.json" {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return os.WriteFile(target, data, 0o644)
	})
	if err != nil {
		t.Fatalf("copy fixture tree %s: %v", src, err)
	}
	return dst
}

// fxFiles reads a fixture tree into []File, skipping the oracle file expected.json.
func fxFiles(t *testing.T, dir string) []File {
	t.Helper()
	var files []File
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if d.Name() == "expected.json" {
			return nil
		}
		rel, relErr := filepath.Rel(dir, path)
		if relErr != nil {
			return relErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		files = append(files, File{Path: filepath.ToSlash(rel), Content: string(data)})
		return nil
	})
	if err != nil {
		t.Fatalf("read fixture tree %s: %v", dir, err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return files
}

// fxDiagStrings renders diagnostics for failure messages.
func fxDiagStrings(diags []Diagnostic) string {
	parts := make([]string, 0, len(diags))
	for _, d := range diags {
		parts = append(parts, fmt.Sprintf("%s %s:%d:%d %s", d.Code, d.Path, d.Line, d.Column, d.Severity))
	}
	return "[" + strings.Join(parts, ", ") + "]"
}

// fxCompareDiags compares the expected diagnostics with the reported ones field by
// field and in order (the validator sorts by path -> line -> column -> code).
func fxCompareDiags(t *testing.T, want []fxDiag, got []Diagnostic) {
	t.Helper()
	if len(want) != len(got) {
		t.Fatalf("diagnostic count mismatch: want %d, got %d; got %s", len(want), len(got), fxDiagStrings(got))
	}
	for i := range want {
		w, g := want[i], got[i]
		if w.Code != g.Code || w.Path != g.Path || w.Line != g.Line || w.Column != g.Column ||
			w.Severity != g.Severity || w.Pointer != g.Pointer {
			t.Errorf("diagnostic %d mismatch:\n  want %s %s:%d:%d %s ptr=%q\n  got  %s %s:%d:%d %s ptr=%q",
				i, w.Code, w.Path, w.Line, w.Column, w.Severity, w.Pointer,
				g.Code, g.Path, g.Line, g.Column, g.Severity, g.Pointer)
		}
	}
}

// fxHasCode reports whether the diagnostics contain the given code.
func fxHasCode(diags []Diagnostic, code string) bool {
	for _, d := range diags {
		if d.Code == code {
			return true
		}
	}
	return false
}
// fxRunCase validates one invalid case tree following the contract of its
// expected.json.
func fxRunCase(t *testing.T, c fxCase, dir string) []Diagnostic {
	t.Helper()

	if c.ValidateMode == "parse" {
		// Parse only runs the L0/L1 stages; that is where the unsafe-path case lives,
		// because a path with a ".." segment cannot exist on disk.
		files := fxFiles(t, dir)
		for _, f := range c.InjectFiles {
			files = append(files, File{Path: f.Path, Content: f.Content})
		}
		_, diags := Parse(files)
		return diags
	}

	tmp := fxCopyTree(t, dir)
	if c.RuntimeSetup != nil && c.RuntimeSetup.Symlink != nil {
		link := filepath.Join(tmp, filepath.FromSlash(c.RuntimeSetup.Symlink.Path))
		if err := os.Symlink(c.RuntimeSetup.Symlink.Target, link); err != nil {
			t.Skipf("case %s needs a symlink (%s -> %s) that this host cannot create: %v",
				c.Case, c.RuntimeSetup.Symlink.Path, c.RuntimeSetup.Symlink.Target, err)
		}
	}
	opts := Options{WorkspaceID: c.Options["workspace_id"]}
	_, diags := Validate(os.DirFS(tmp), opts)
	return diags
}

// TestFixturesValidTrees validates the four valid fixture trees against
// testdata/expectations.json (sha256, ok flag and the exact diagnostic list).
func TestFixturesValidTrees(t *testing.T) {
	var exp fxExpectations
	fxReadJSON(t, filepath.Join(fxTestdataDir, "expectations.json"), &exp)

	if exp.ValidatorVersion != ValidatorVersion {
		t.Fatalf("expectations.json pins validator_version %q, package reports %q", exp.ValidatorVersion, ValidatorVersion)
	}
	if exp.SchemaVersion != SupportedSchemaVersion {
		t.Fatalf("expectations.json pins schema_version %q, package reports %q", exp.SchemaVersion, SupportedSchemaVersion)
	}

	names := make([]string, 0, len(exp.Valid))
	for name := range exp.Valid {
		names = append(names, name)
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("expectations.json lists no valid fixture tree")
	}

	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			want := exp.Valid[name]
			dir := filepath.Join(fxTestdataDir, filepath.FromSlash(name))
			if _, err := os.Stat(dir); err != nil {
				t.Fatalf("fixture tree %s missing: %v", dir, err)
			}
			res, diags := Validate(os.DirFS(dir), Options{})
			if res.ValidatorVersion != ValidatorVersion {
				t.Errorf("validator version = %q, want %q", res.ValidatorVersion, ValidatorVersion)
			}
			if res.SchemaVersion != SupportedSchemaVersion {
				t.Errorf("schema version = %q, want %q", res.SchemaVersion, SupportedSchemaVersion)
			}
			if res.SHA256 != want.SHA256 {
				t.Errorf("sha256 = %q, want %q", res.SHA256, want.SHA256)
			}
			if res.OK != want.OK {
				t.Errorf("ok = %v, want %v", res.OK, want.OK)
			}
			fxCompareDiags(t, want.ExpectedDiagnostics, diags)
		})
	}
}

// TestFixturesCRLFHashInvariance proves that the canonical hash does not depend on
// the line endings: valid/minimal and valid/crlf hold the same content with LF and
// CRLF respectively and must produce the very same sha256.
func TestFixturesCRLFHashInvariance(t *testing.T) {
	minimalDir := filepath.Join(fxTestdataDir, "valid", "minimal")
	crlfDir := filepath.Join(fxTestdataDir, "valid", "crlf")

	minRes, minDiags := Validate(os.DirFS(minimalDir), Options{})
	crlfRes, crlfDiags := Validate(os.DirFS(crlfDir), Options{})

	if len(minDiags) != 0 {
		t.Fatalf("valid/minimal must be clean, got %s", fxDiagStrings(minDiags))
	}
	if len(crlfDiags) != 0 {
		t.Fatalf("valid/crlf must be clean, got %s", fxDiagStrings(crlfDiags))
	}
	if minRes.SHA256 != crlfRes.SHA256 {
		t.Fatalf("canonical hash changed with line endings: minimal=%s crlf=%s", minRes.SHA256, crlfRes.SHA256)
	}

	// Guard against a vacuous check: the two trees must really differ on disk.
	minRaw, err := os.ReadFile(filepath.Join(minimalDir, "factory.yaml"))
	if err != nil {
		t.Fatalf("read minimal factory.yaml: %v", err)
	}
	crlfRaw, err := os.ReadFile(filepath.Join(crlfDir, "factory.yaml"))
	if err != nil {
		t.Fatalf("read crlf factory.yaml: %v", err)
	}
	if strings.Contains(string(minRaw), "\r\n") {
		t.Error("valid/minimal is expected to use LF line endings")
	}
	if !strings.Contains(string(crlfRaw), "\r\n") {
		t.Error("valid/crlf is expected to use CRLF line endings")
	}
}

// TestFixturesInvalidCases validates every invalid fixture case against the
// expected.json stored next to it.
func TestFixturesInvalidCases(t *testing.T) {
	invalidDir := filepath.Join(fxTestdataDir, "invalid")
	entries, err := os.ReadDir(invalidDir)
	if err != nil {
		t.Fatalf("read %s: %v", invalidDir, err)
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			names = append(names, e.Name())
		}
	}
	sort.Strings(names)
	if len(names) == 0 {
		t.Fatal("no invalid fixture case found")
	}

	for _, name := range names {
		name := name
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(invalidDir, name)
			var c fxCase
			fxReadJSON(t, filepath.Join(dir, "expected.json"), &c)
			if c.Case != name {
				t.Errorf("expected.json case = %q, directory = %q", c.Case, name)
			}
			if c.Implemented != nil && !*c.Implemented {
				t.Skipf("%s: %s", c.TargetCode, c.Notes)
			}
			if c.TargetCode == "" {
				t.Fatal("expected.json has no target_code")
			}
			diags := fxRunCase(t, c, dir)
			fxCompareDiags(t, c.Expected, diags)
			if !fxHasCode(diags, c.TargetCode) {
				t.Errorf("target code %s was not reported; got %s", c.TargetCode, fxDiagStrings(diags))
			}
		})
	}
}

// TestFixturesCaseCatalogue checks that testdata/cases.json and the invalid/
// directory describe the same set of cases.
func TestFixturesCaseCatalogue(t *testing.T) {
	var catalogue []fxCatalogueEntry
	fxReadJSON(t, filepath.Join(fxTestdataDir, "cases.json"), &catalogue)
	if len(catalogue) == 0 {
		t.Fatal("cases.json is empty")
	}

	onDisk := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(fxTestdataDir, "invalid"))
	if err != nil {
		t.Fatalf("read invalid dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			onDisk[e.Name()] = true
		}
	}

	for _, entry := range catalogue {
		if !onDisk[entry.Name] {
			t.Errorf("case %s is in cases.json but has no directory", entry.Name)
			continue
		}
		delete(onDisk, entry.Name)
		if entry.ExpectedJSON == "" {
			t.Errorf("case %s has no expected_json path in the catalogue", entry.Name)
			continue
		}
		if _, err := os.Stat(filepath.Join(fxTestdataDir, filepath.FromSlash(entry.ExpectedJSON))); err != nil {
			t.Errorf("case %s: expected.json not found at %s: %v", entry.Name, entry.ExpectedJSON, err)
		}
	}
	for name := range onDisk {
		t.Errorf("case %s exists on disk but is missing from cases.json", name)
	}
}

// fxAllCodes lists every diagnostic code of F15 design §5.
func fxAllCodes() []string {
	return []string{
		"E0101_FACTORY_YAML_MISSING", "E0102_TREE_PATH_UNSAFE", "E0103_TREE_SYMLINK",
		"E0104_TREE_TOO_LARGE", "E0105_TREE_MIXED_ROOTS", "E0106_FRONTMATTER_MISSING",
		"E0107_FILE_NOT_UTF8", "E0201_YAML_SYNTAX", "E0202_YAML_DUPLICATE_KEY",
		"E0203_FRONTMATTER_UNCLOSED", "E0301_SCHEMA_UNKNOWN_FIELD", "E0302_SCHEMA_VERSION",
		"E0303_XAEGIS_UNKNOWN_KEY", "E0304_EXTENSION_SHAPE", "E0401_REF_WORKER_MISSING",
		"E0402_REF_RUNNER_MISSING", "E0403_REF_STAGE_MISSING", "E0404_STAGE_PROMPT_FILE",
		"E0405_REF_REPO_NOT_DECLARED", "E0406_REF_SCORER_TARGET", "E0407_BENCHMARK_TASK_SET",
		"E0408_SPAWNABLEBY_UNKNOWN", "E0409_REF_ROUTER_MISSING", "E0410_IMPORT_UNRESOLVED",
		"E0501_FOREMAN_COUNT", "E0502_STAGE_NAME_DUPLICATE", "E0503_STAGE_EDGE_INVALID",
		"E0504_STAGE_END_UNREACHABLE", "E0505_SCOPE_CONTAINMENT_CYCLE",
		"E0506_FOREMAN_IN_NESTED_SCOPE", "E0507_FOREMAN_NOT_ROOT",
		"E0508_SPAWNABLEBY_WITH_BLUEPRINT", "E0509_MODEL_HARNESS_XOR",
		"E0510_CODEFORGE_AMBIGUOUS", "E0511_SCORER_TARGET_COUNT", "E0512_SCORER_LABELS",
		"E0513_BENCHMARK_TARGET_COUNT", "E0514_BENCHMARK_REPO_SHA", "E0515_AUTOMATION_TARGET",
		"E0516_SCORER_BUDGET_INVALID", "E0517_BUDGET_BOUNDS", "E0518_XAEGIS_WORKSPACE_MISMATCH",
		"E0519_HARNESS_CONFLICT", "E0520_ENGINE_OR_PROFILE_UNKNOWN", "E0521_SELFIMPROVEMENT_MODE",
		"E0522_ALIAS_INVALID", "E0523_STAGE_PROMPT_MISSING", "E0524_ROUTER_TARGET",
		"E0525_SKILL_INVALID", "E0526_ROUTER_RULE_INVALID", "E0527_HARNESS_UNSUPPORTED",
		"E0528_HOOKS_UNSUPPORTED", "E0529_AUTH_SECRET_NOT_FORWARDABLE",
		"E0530_BENCHMARK_CONFIG_INVALID", "E0531_BENCHMARK_BRANCH_OVERRIDES",
		"E0532_SCORER_RUBRIC_MISSING", "W0301_UNKNOWN_PATH", "W0302_STAGE_PROMPT_UNUSED",
		"W0303_EXTENSION_GATED", "W0304_SECRET_LIKE_CONTENT", "W0305_SCORER_BUDGET_DEFAULTED",
	}
}

// fxKnownGaps documents the codes of F15 design §5 that have no working fixture,
// with the reason, so the gap is never silent.
func fxKnownGaps() map[string]string {
	return map[string]string{
		"E0104_TREE_TOO_LARGE": "no fixture on purpose: the case needs a file above the 1 MiB per-file cap, which the fixture set itself must respect",
		"E0525_SKILL_INVALID": "declared in errors.go but the validator never emits it",
		"E0527_HARNESS_UNSUPPORTED": "declared in errors.go but the validator never emits it",
		"E0528_HOOKS_UNSUPPORTED": "declared in errors.go but the validator never emits it",
		"E0529_AUTH_SECRET_NOT_FORWARDABLE": "declared in errors.go but the validator never emits it",
	}
}

// TestFixturesCodeCoverage makes sure every diagnostic code of §5 is covered by a
// fixture case, so a new code cannot land without a fixture.
func TestFixturesCodeCoverage(t *testing.T) {
	cases := map[string]bool{}
	entries, err := os.ReadDir(filepath.Join(fxTestdataDir, "invalid"))
	if err != nil {
		t.Fatalf("read invalid dir: %v", err)
	}
	for _, e := range entries {
		if e.IsDir() {
			cases[e.Name()] = true
		}
	}

	gaps := fxKnownGaps()
	for _, code := range fxAllCodes() {
		if cases[code] {
			continue
		}
		if _, ok := gaps[code]; ok {
			continue
		}
		t.Errorf("diagnostic code %s has no fixture case; add testdata/invalid/%s/ or document it in fxKnownGaps()", code, code)
	}
	for code := range gaps {
		if !cases[code] {
			t.Logf("gap %s has no case directory yet (reason: %s)", code, gaps[code])
		}
	}
}

// TestFixturesKnownGaps skips the codes without a working fixture, each with an
// explicit reason instead of staying silent.
func TestFixturesKnownGaps(t *testing.T) {
	for code, reason := range fxKnownGaps() {
		code, reason := code, reason
		t.Run(code, func(t *testing.T) {
			t.Skipf("no working fixture for %s: %s", code, reason)
		})
	}
}