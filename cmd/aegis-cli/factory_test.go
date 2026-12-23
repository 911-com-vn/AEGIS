package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

const (
	testFactoryYAML = `schemaVersion: "0.2.0"
name: Fixture Factory
description: Base fixture factory definition.
repositories:
  - owner: acme
    name: demo-app
workerDefaults: {}
`

	testForemanWorkerMD = `---
workerRole: foreman
description: Coordinates the work of the factory.
---

You are the foreman worker. Break the work down, dispatch other workers and
summarise the result for the human reviewer.
`

	// Same shape as testdata/invalid/E0403_REF_STAGE_MISSING: the automation
	// targets blueprint stage "ghost", which does not exist.
	testInvalidAutomationMD = `---
displayName: Nightly triage
stage: ghost
triggers:
  - provider: github
    event: pull_request_opened
---

Triage the incoming pull request.
`

	testUnknownPathLine = "notes.txt:1:1: warning W0301_UNKNOWN_PATH: path is not part of the Open Factory Spec v0.2.0 layout"
	testGHWarningLine   = "::warning file=notes.txt,line=1,col=1::W0301_UNKNOWN_PATH path is not part of the Open Factory Spec v0.2.0 layout"
)

// TestFactoryHelperProcess is the subprocess entry point used to observe real
// process exit codes (runFactory calls os.Exit).
func TestFactoryHelperProcess(t *testing.T) {
	if os.Getenv("AEGIS_FACTORY_CLI_HELPER") != "1" {
		return
	}
	var args []string
	for i, arg := range os.Args {
		if arg == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	// Mirror main.go: os.Args[1] == "factory", then hand os.Args[2:] to runFactory.
	if len(args) == 0 || args[0] != "factory" {
		t.Fatalf("helper expects args starting with %q, got %v", "factory", args)
	}
	runFactory(args[1:])
	os.Exit(0)
}

type factoryCLIResult struct {
	stdout string
	stderr string
	exit   int
}

// runFactoryCLI executes the test binary as the CLI helper in a clean
// environment: no gateway URL, no DB DSN and no OIDC token are reachable.
func runFactoryCLI(t *testing.T, args ...string) factoryCLIResult {
	t.Helper()
	cmdArgs := append([]string{"-test.run=^TestFactoryHelperProcess$", "--"}, args...)
	cmd := exec.Command(os.Args[0], cmdArgs...)

	env := make([]string, 0, len(os.Environ())+3)
	for _, kv := range os.Environ() {
		upper := strings.ToUpper(kv)
		if strings.HasPrefix(upper, "AEGIS_FACTORY_CLI_HELPER=") ||
			strings.HasPrefix(upper, "AEGIS_GATEWAY_URL=") ||
			strings.HasPrefix(upper, "AEGIS_PG_DSN=") ||
			strings.HasPrefix(upper, "AEGIS_OIDC_TOKEN=") {
			continue
		}
		env = append(env, kv)
	}
	env = append(env,
		"AEGIS_FACTORY_CLI_HELPER=1",
		"AEGIS_GATEWAY_URL=http://127.0.0.1:1",
		"AEGIS_PG_DSN=postgres://nobody:nothing@127.0.0.1:1/does_not_exist",
	)
	cmd.Env = env

	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exit := 0
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			t.Fatalf("run CLI helper: %v (stderr: %s)", err, stderr.String())
		}
		exit = exitErr.ExitCode()
	}
	return factoryCLIResult{stdout: stdout.String(), stderr: stderr.String(), exit: exit}
}

func writeFactoryTree(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir for %s: %v", rel, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", rel, err)
		}
	}
	return dir
}

func withExtraFiles(base map[string]string, extra map[string]string) map[string]string {
	out := make(map[string]string, len(base)+len(extra))
	for k, v := range base {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func minimalTreeFiles(extra map[string]string) map[string]string {
	return withExtraFiles(map[string]string{
		"factory.yaml":              testFactoryYAML,
		"workers/foreman/worker.md": testForemanWorkerMD,
	}, extra)
}

func invalidE0403TreeFiles(extra map[string]string) map[string]string {
	return withExtraFiles(map[string]string{
		"factory.yaml":                      testFactoryYAML,
		"automations/nightly/automation.md": testInvalidAutomationMD,
	}, extra)
}

func TestFactoryValidateValidExitsZero(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(nil))
	got := runFactoryCLI(t, "factory", "validate", dir)
	if got.exit != 0 {
		t.Fatalf("exit = %d, want 0 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	if got.stdout != "" {
		t.Errorf("stdout = %q, want empty on clean valid tree", got.stdout)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}
}

func TestFactoryValidateWarningOnlyExitsZero(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(map[string]string{
		"notes.txt": "not part of the Open Factory Spec layout\n",
	}))
	got := runFactoryCLI(t, "factory", "validate", dir)
	if got.exit != 0 {
		t.Fatalf("exit = %d, want 0 for warning-only tree (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	if got.stdout != testUnknownPathLine+"\n" {
		t.Errorf("stdout = %q, want %q", got.stdout, testUnknownPathLine+"\n")
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}
}

func TestFactoryValidateInvalidExitsOne(t *testing.T) {
	dir := writeFactoryTree(t, invalidE0403TreeFiles(nil))
	got := runFactoryCLI(t, "factory", "validate", dir)
	if got.exit != 1 {
		t.Fatalf("exit = %d, want 1 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 1 {
		t.Fatalf("stdout has %d lines, want 1: %q", len(lines), got.stdout)
	}
	re := regexp.MustCompile(`^automations/nightly/automation\.md:3:8: error E0403_REF_STAGE_MISSING: .+$`)
	if !re.MatchString(lines[0]) {
		t.Errorf("stdout line = %q, want match %s", lines[0], re)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}
}

func TestFactoryValidateTextFormatOrdersErrorBeforeWarning(t *testing.T) {
	dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{
		"notes.txt": "stray file\n",
	}))
	got := runFactoryCLI(t, "factory", "validate", dir)
	if got.exit != 1 {
		t.Fatalf("exit = %d, want 1 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout has %d lines, want 2: %q", len(lines), got.stdout)
	}
	if !strings.HasPrefix(lines[0], "automations/nightly/automation.md:3:8: error E0403_REF_STAGE_MISSING: ") {
		t.Errorf("line 0 = %q, want path:line:col: severity CODE: message for E0403", lines[0])
	}
	if lines[1] != testUnknownPathLine {
		t.Errorf("line 1 = %q, want %q", lines[1], testUnknownPathLine)
	}
}

func TestFactoryValidateGitHubAnnotationsFormat(t *testing.T) {
	dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{
		"notes.txt": "stray file\n",
	}))
	got := runFactoryCLI(t, "factory", "validate", dir, "--github-annotations")
	if got.exit != 1 {
		t.Fatalf("exit = %d, want 1 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
	if len(lines) != 2 {
		t.Fatalf("stdout has %d lines, want 2: %q", len(lines), got.stdout)
	}
	re := regexp.MustCompile(`^::error file=automations/nightly/automation\.md,line=3,col=8::E0403_REF_STAGE_MISSING .+$`)
	if !re.MatchString(lines[0]) {
		t.Errorf("line 0 = %q, want match %s", lines[0], re)
	}
	if lines[1] != testGHWarningLine {
		t.Errorf("line 1 = %q, want %q", lines[1], testGHWarningLine)
	}

	// Warning-only tree stays exit 0 with --github-annotations.
	warnDir := writeFactoryTree(t, minimalTreeFiles(map[string]string{"notes.txt": "stray\n"}))
	warn := runFactoryCLI(t, "factory", "validate", warnDir, "--github-annotations")
	if warn.exit != 0 {
		t.Fatalf("warning-only exit = %d, want 0", warn.exit)
	}
	if warn.stdout != testGHWarningLine+"\n" {
		t.Errorf("warning-only stdout = %q, want %q", warn.stdout, testGHWarningLine+"\n")
	}
}

func TestFormatGitHubAnnotationEscaping(t *testing.T) {
	d := definition.Diagnostic{
		Severity: definition.SeverityError,
		Code:     "E0403_REF_STAGE_MISSING",
		Path:     "dir/a,b:c%25.yaml",
		Line:     41,
		Column:   14,
		Message:  "bad\nline: 50% done, really\r\nend",
	}
	got := formatGitHubAnnotation(d)
	want := "::error file=dir/a%2Cb%3Ac%2525.yaml,line=41,col=14::E0403_REF_STAGE_MISSING bad%0Aline: 50%25 done, really%0D%0Aend"
	if got != want {
		t.Errorf("formatGitHubAnnotation() = %q, want %q", got, want)
	}

	w := definition.Diagnostic{
		Severity: definition.SeverityWarning,
		Code:     "W0301_UNKNOWN_PATH",
		Path:     "notes.txt",
		Line:     0,
		Column:   0,
		Message:  "stray",
	}
	wantW := "::warning file=notes.txt,line=1,col=1::W0301_UNKNOWN_PATH stray"
	if got := formatGitHubAnnotation(w); got != wantW {
		t.Errorf("warning annotation = %q, want %q", got, wantW)
	}
}

func TestFactoryValidateJSONValidReport(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(nil))
	got := runFactoryCLI(t, "factory", "validate", dir, "--json")
	if got.exit != 0 {
		t.Fatalf("exit = %d, want 0 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty (JSON output must be stdout only)", got.stderr)
	}
	if !strings.HasSuffix(got.stdout, "\n") {
		t.Errorf("JSON output must end with newline")
	}

	var raw map[string]json.RawMessage
	if err := json.Unmarshal([]byte(got.stdout), &raw); err != nil {
		t.Fatalf("stdout is not a single JSON object: %v\n%s", err, got.stdout)
	}
	for _, key := range []string{"ok", "sha256", "schema_version", "validator_version", "summary", "diagnostics", "truncated"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("JSON report missing key %q", key)
		}
	}
	if d := strings.TrimSpace(string(raw["diagnostics"])); d != "[]" {
		t.Errorf("diagnostics JSON = %s, want [] (empty array, not null)", d)
	}

	var report definition.Result
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	want, _ := definition.Validate(os.DirFS(dir), definition.Options{})
	if !reflect.DeepEqual(&report, want) {
		t.Errorf("--json report differs from definition.Validate result:\n got: %+v\nwant: %+v", &report, want)
	}
	if !report.OK || report.Truncated {
		t.Errorf("ok=%v truncated=%v, want true/false", report.OK, report.Truncated)
	}
	if report.SchemaVersion != "0.2.0" || report.ValidatorVersion != definition.ValidatorVersion {
		t.Errorf("schema_version=%q validator_version=%q", report.SchemaVersion, report.ValidatorVersion)
	}
	if len(report.SHA256) != 64 {
		t.Errorf("sha256 = %q, want 64 hex chars", report.SHA256)
	}
	if report.Summary.Name != "Fixture Factory" {
		t.Errorf("summary.name = %q, want Fixture Factory", report.Summary.Name)
	}
	if len(report.Diagnostics) != 0 {
		t.Errorf("diagnostics = %d, want 0", len(report.Diagnostics))
	}
}

func TestFactoryValidateJSONInvalidReport(t *testing.T) {
	dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{
		"notes.txt": "stray file\n",
	}))
	got := runFactoryCLI(t, "factory", "validate", dir, "--json")
	if got.exit != 1 {
		t.Fatalf("exit = %d, want 1 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	var report definition.Result
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("stdout is not a single ValidationReport: %v\n%s", err, got.stdout)
	}
	want, _ := definition.Validate(os.DirFS(dir), definition.Options{})
	if !reflect.DeepEqual(&report, want) {
		t.Errorf("--json report differs from definition.Validate result:\n got: %+v\nwant: %+v", &report, want)
	}
	if report.OK {
		t.Errorf("ok = true, want false")
	}
	if report.Truncated {
		t.Errorf("truncated = true, want false")
	}
	if report.SchemaVersion != "0.2.0" || report.ValidatorVersion != definition.ValidatorVersion {
		t.Errorf("schema_version=%q validator_version=%q", report.SchemaVersion, report.ValidatorVersion)
	}
	if len(report.SHA256) != 64 {
		t.Errorf("sha256 = %q, want 64 hex chars", report.SHA256)
	}
	if report.Summary.Name != "Fixture Factory" {
		t.Errorf("summary.name = %q, want Fixture Factory", report.Summary.Name)
	}
	if len(report.Diagnostics) != 2 {
		t.Fatalf("diagnostics = %d, want 2: %+v", len(report.Diagnostics), report.Diagnostics)
	}
	errDiag := report.Diagnostics[0]
	if errDiag.Severity != "error" || errDiag.Code != "E0403_REF_STAGE_MISSING" ||
		errDiag.Path != "automations/nightly/automation.md" || errDiag.Line != 3 || errDiag.Column != 8 ||
		errDiag.Pointer != "/stage" || errDiag.Message == "" {
		t.Errorf("unexpected error diagnostic: %+v", errDiag)
	}
	warnDiag := report.Diagnostics[1]
	if warnDiag.Severity != "warning" || warnDiag.Code != "W0301_UNKNOWN_PATH" ||
		warnDiag.Path != "notes.txt" || warnDiag.Line != 1 || warnDiag.Column != 1 {
		t.Errorf("unexpected warning diagnostic: %+v", warnDiag)
	}
}

func TestFactoryValidateQuiet(t *testing.T) {
	t.Run("warning only prints nothing and exits 0", func(t *testing.T) {
		dir := writeFactoryTree(t, minimalTreeFiles(map[string]string{"notes.txt": "stray\n"}))
		got := runFactoryCLI(t, "factory", "validate", dir, "--quiet")
		if got.exit != 0 {
			t.Fatalf("exit = %d, want 0", got.exit)
		}
		if got.stdout != "" {
			t.Errorf("stdout = %q, want empty", got.stdout)
		}
	})

	t.Run("invalid prints only errors", func(t *testing.T) {
		dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{"notes.txt": "stray\n"}))
		got := runFactoryCLI(t, "factory", "validate", "--quiet", dir, "--github-annotations")
		if got.exit != 1 {
			t.Fatalf("exit = %d, want 1", got.exit)
		}
		lines := strings.Split(strings.TrimSuffix(got.stdout, "\n"), "\n")
		if len(lines) != 1 || !strings.HasPrefix(lines[0], "::error file=automations/nightly/automation.md,line=3,col=8::") {
			t.Errorf("stdout = %q, want only the error annotation", got.stdout)
		}
	})

	t.Run("quiet with json keeps the full report", func(t *testing.T) {
		dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{"notes.txt": "stray\n"}))
		got := runFactoryCLI(t, "factory", "validate", dir, "--quiet", "--json")
		if got.exit != 1 {
			t.Fatalf("exit = %d, want 1", got.exit)
		}
		var report definition.Result
		if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
			t.Fatalf("unmarshal: %v\n%s", err, got.stdout)
		}
		if len(report.Diagnostics) != 2 {
			t.Errorf("diagnostics = %d, want 2 (quiet must not trim JSON report)", len(report.Diagnostics))
		}
	})
}

func TestFactoryValidateMaxErrors(t *testing.T) {
	dir := writeFactoryTree(t, invalidE0403TreeFiles(map[string]string{"notes.txt": "stray\n"}))

	got := runFactoryCLI(t, "factory", "validate", dir, "--max-errors", "1", "--json")
	if got.exit != 1 {
		t.Fatalf("exit = %d, want 1 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	var report definition.Result
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("unmarshal: %v\n%s", err, got.stdout)
	}
	if !report.Truncated {
		t.Errorf("truncated = false, want true with --max-errors 1 on 2 diagnostics")
	}
	if report.OK {
		t.Errorf("ok = true, want false (the remaining error is still an error)")
	}
	if len(report.Diagnostics) != 1 || report.Diagnostics[0].Code != "E0403_REF_STAGE_MISSING" {
		t.Errorf("diagnostics = %+v, want only E0403_REF_STAGE_MISSING", report.Diagnostics)
	}

	text := runFactoryCLI(t, "factory", "validate", "--max-errors=1", dir)
	if text.exit != 1 {
		t.Fatalf("text exit = %d, want 1", text.exit)
	}
	if lines := strings.Split(strings.TrimSuffix(text.stdout, "\n"), "\n"); len(lines) != 1 {
		t.Errorf("text stdout has %d lines, want 1: %q", len(lines), text.stdout)
	}

	// Without the cap both diagnostics are present and truncated is false.
	uncapped := runFactoryCLI(t, "factory", "validate", dir, "--json")
	if uncapped.exit != 1 {
		t.Fatalf("uncapped exit = %d, want 1", uncapped.exit)
	}
	var full definition.Result
	if err := json.Unmarshal([]byte(uncapped.stdout), &full); err != nil {
		t.Fatalf("unmarshal uncapped: %v", err)
	}
	if full.Truncated || len(full.Diagnostics) != 2 {
		t.Errorf("uncapped truncated=%v diagnostics=%d, want false/2", full.Truncated, len(full.Diagnostics))
	}

	// Invalid --max-errors values are usage errors (exit 2).
	bad := [][]string{
		{"--max-errors", "0"},
		{"--max-errors", "-3"},
		{"--max-errors", "abc"},
		{"--max-errors", "1.5"},
		{"--max-errors"},
		{"--max-errors="},
	}
	for _, flags := range bad {
		args := append([]string{"factory", "validate", dir}, flags...)
		res := runFactoryCLI(t, args...)
		if res.exit != 2 {
			t.Errorf("args %v: exit = %d, want 2 (stdout=%q stderr=%q)", flags, res.exit, res.stdout, res.stderr)
		}
		if res.stdout != "" {
			t.Errorf("args %v: stdout = %q, want empty on usage error", flags, res.stdout)
		}
		if !strings.Contains(res.stderr, "--max-errors") {
			t.Errorf("args %v: stderr = %q, want mention of --max-errors", flags, res.stderr)
		}
	}
}

func TestFactoryValidateUsageAndIOErrors(t *testing.T) {
	validDir := writeFactoryTree(t, minimalTreeFiles(nil))
	filePath := filepath.Join(t.TempDir(), "factory.yaml")
	if err := os.WriteFile(filePath, []byte(testFactoryYAML), 0o644); err != nil {
		t.Fatalf("write file: %v", err)
	}
	missing := filepath.Join(t.TempDir(), "does-not-exist")

	cases := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"no subcommand", []string{"factory"}, "usage: aegis factory"},
		{"unknown subcommand", []string{"factory", "frobnicate"}, "unknown subcommand frobnicate"},
		{"missing path", []string{"factory", "validate"}, "missing <path>"},
		{"empty path", []string{"factory", "validate", ""}, "<path> must not be empty"},
		{"too many paths", []string{"factory", "validate", validDir, validDir}, "expected one <path>, got 2"},
		{"unknown flag", []string{"factory", "validate", "--bogus", validDir}, "unknown flag --bogus"},
		{"bad bool value", []string{"factory", "validate", "--json=maybe", validDir}, "invalid value"},
		{"nonexistent path", []string{"factory", "validate", missing}, "cannot read"},
		{"file instead of directory", []string{"factory", "validate", filePath}, "is not a directory"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runFactoryCLI(t, tc.args...)
			if got.exit != 2 {
				t.Errorf("exit = %d, want 2 (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
			}
			if got.stdout != "" {
				t.Errorf("stdout = %q, want empty on usage/IO error", got.stdout)
			}
			if !strings.Contains(got.stderr, tc.wantStderr) {
				t.Errorf("stderr = %q, want substring %q", got.stderr, tc.wantStderr)
			}
		})
	}
}

func TestFactoryHelp(t *testing.T) {
	got := runFactoryCLI(t, "factory", "--help")
	if got.exit != 0 {
		t.Fatalf("exit = %d, want 0", got.exit)
	}
	if !strings.Contains(got.stdout, "usage: aegis factory") || !strings.Contains(got.stdout, "validate") {
		t.Errorf("stdout = %q, want factory usage", got.stdout)
	}
	if got.stderr != "" {
		t.Errorf("stderr = %q, want empty", got.stderr)
	}

	got = runFactoryCLI(t, "factory", "validate", "--help")
	if got.exit != 0 {
		t.Fatalf("validate --help exit = %d, want 0", got.exit)
	}
	for _, want := range []string{"usage: aegis factory validate", "--json", "--github-annotations", "--quiet", "--max-errors"} {
		if !strings.Contains(got.stdout, want) {
			t.Errorf("validate help missing %q:\n%s", want, got.stdout)
		}
	}
}

func TestFactoryValidateFlagOrderAndTerminator(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(nil))

	// Flags after the positional path.
	got := runFactoryCLI(t, "factory", "validate", dir, "--json")
	if got.exit != 0 {
		t.Fatalf("flags-after-path exit = %d, want 0 (stderr=%q)", got.exit, got.stderr)
	}
	var report definition.Result
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("flags-after-path stdout is not JSON: %v\n%s", err, got.stdout)
	}
	if !report.OK {
		t.Errorf("ok = false, want true")
	}

	// "--" terminates flag parsing.
	got = runFactoryCLI(t, "factory", "validate", "--json", "--", dir)
	if got.exit != 0 {
		t.Fatalf("terminator exit = %d, want 0 (stderr=%q)", got.exit, got.stderr)
	}
	if err := json.Unmarshal([]byte(got.stdout), &report); err != nil {
		t.Fatalf("terminator stdout is not JSON: %v\n%s", err, got.stdout)
	}
}

// The CLI validates the real tree as-is: it must not hide expected.json.
// On a fixture directory that oracle file is an unknown path (W0301), which
// is a warning and therefore still exits 0.
func TestFactoryValidateDoesNotSkipExpectedJSON(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(map[string]string{
		"expected.json": `{"expected_diagnostics":[]}`,
	}))
	got := runFactoryCLI(t, "factory", "validate", dir)
	if got.exit != 0 {
		t.Fatalf("exit = %d, want 0 (warning-only) (stdout=%q stderr=%q)", got.exit, got.stdout, got.stderr)
	}
	want := "expected.json:1:1: warning W0301_UNKNOWN_PATH: path is not part of the Open Factory Spec v0.2.0 layout\n"
	if got.stdout != want {
		t.Errorf("stdout = %q, want %q", got.stdout, want)
	}
}

func TestFactoryMainDirect(t *testing.T) {
	dir := writeFactoryTree(t, minimalTreeFiles(nil))
	var stdout, stderr bytes.Buffer
	if code := factoryMain([]string{"validate", dir}, &stdout, &stderr); code != 0 {
		t.Errorf("code = %d, want 0 (stderr=%q)", code, stderr.String())
	}
	if stdout.Len() != 0 || stderr.Len() != 0 {
		t.Errorf("stdout=%q stderr=%q, want both empty", stdout.String(), stderr.String())
	}

	stdout.Reset()
	stderr.Reset()
	if code := factoryMain([]string{"validate"}, &stdout, &stderr); code != 2 {
		t.Errorf("missing path code = %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "missing <path>") {
		t.Errorf("stderr = %q, want missing <path>", stderr.String())
	}
}
