// compile_test.go — unit tests of the F16 blueprint compiler (design §5.1, §5.4, §5.6).
package blueprint

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"

	"github.com/aegis/aegis/internal/factory/definition"
)

// loadFixture turns a fixture tree into an immutable F15 snapshot.
func loadFixture(t *testing.T, dir string) definition.Snapshot {
	t.Helper()
	root := filepath.Join("testdata", dir)
	var files []definition.File
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return relErr
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		files = append(files, definition.File{Path: filepath.ToSlash(rel), Content: string(data)})
		return nil
	})
	if err != nil {
		t.Fatalf("read fixture %s: %v", root, err)
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	return definition.Snapshot{ID: "fdef_FIXTURESNAPSHOT0000000000", Files: files}
}

// TestCompileStagesFixture compiles the 3-stage fixture with two gates and one
// inline nested scope.
func TestCompileStagesFixture(t *testing.T) {
	compiled, err := Compile(loadFixture(t, "stages"))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}

	if compiled.Worker != "foreman" {
		t.Errorf("root worker = %q, want foreman", compiled.Worker)
	}
	if len(compiled.Start) != 1 || compiled.Start[0].Target != "spec" {
		t.Errorf("start = %+v, want one edge to spec", compiled.Start)
	}
	if len(compiled.Stages) != 4 {
		t.Errorf("stages = %d, want 4 (spec, implement, review, nested)", len(compiled.Stages))
	}

	spec, ok := compiled.Stages["spec"]
	if !ok {
		t.Fatal("stage spec is missing")
	}
	if !strings.Contains(spec.Prompt, "Write the specification") {
		t.Errorf("stage spec prompt = %q, want the resolved file content", spec.Prompt)
	}
	if len(spec.Inputs) != 1 || spec.Inputs[0] != "The request text." {
		t.Errorf("stage spec inputs = %v, want [The request text.]", spec.Inputs)
	}
	if len(spec.Outputs) != 1 || spec.Outputs[0] != "The specification." {
		t.Errorf("stage spec outputs = %v, want [The specification.]", spec.Outputs)
	}
	if len(spec.To) != 1 || spec.To[0].Target != "implement" {
		t.Errorf("stage spec edges = %+v, want one edge to implement", spec.To)
	}

	impl, ok := compiled.Stages["implement"]
	if !ok {
		t.Fatal("stage implement is missing")
	}
	if impl.TaskClass != "backend" || impl.Complexity != "medium" {
		t.Errorf("stage implement task class/complexity = %q/%q, want backend/medium", impl.TaskClass, impl.Complexity)
	}
	if len(impl.Gates) != 2 {
		t.Fatalf("stage implement gates = %d, want 2", len(impl.Gates))
	}

	// The gate order comes from the YAML document, not from the map order.
	order := compiled.GateOrder["implement"]
	if len(order) != 2 || order[0] != "zebra_gate" || order[1] != "alpha_gate" {
		t.Errorf("gate order = %v, want [zebra_gate alpha_gate] (YAML document order)", order)
	}
	if impl.Gates[0].Name != "zebra_gate" || impl.Gates[1].Name != "alpha_gate" {
		t.Errorf("gate list = %q,%q, want zebra_gate,alpha_gate", impl.Gates[0].Name, impl.Gates[1].Name)
	}
	if impl.Gates[0].OnApprove != "end" {
		t.Errorf("gate on_approve = %q, want end", impl.Gates[0].OnApprove)
	}
	if impl.Gates[0].Prompt != "Approve the implementation?" {
		t.Errorf("gate prompt = %q", impl.Gates[0].Prompt)
	}

	// The inline nested scope is compiled as its own scope.
	nested, ok := compiled.Stages["nested"]
	if !ok {
		t.Fatal("stage nested is missing")
	}
	if !nested.IsGroup || nested.Scope == nil {
		t.Fatalf("stage nested is not an inline group: %+v", nested)
	}
	if nested.Scope.Worker != "impl" {
		t.Errorf("nested scope worker = %q, want impl", nested.Scope.Worker)
	}
	if len(nested.Scope.Stages) != 1 {
		t.Errorf("nested scope stages = %d, want 1", len(nested.Scope.Stages))
	}
	inner, ok := nested.Scope.Stages["inner"]
	if !ok {
		t.Fatal("nested stage inner is missing")
	}
	if len(inner.ScopePath) != 1 || inner.ScopePath[0] != "nested" {
		t.Errorf("inner scope path = %v, want [nested]", inner.ScopePath)
	}
	if len(nested.Scope.ScopePath) != 1 || nested.Scope.ScopePath[0] != "nested" {
		t.Errorf("nested scope path = %v, want [nested]", nested.Scope.ScopePath)
	}
}

// TestCompileWithoutBlueprint synthesizes the single respond leaf.
func TestCompileWithoutBlueprint(t *testing.T) {
	compiled, err := Compile(loadFixture(t, "blueprint-less"))
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	if compiled.Worker != defaultWorkerOfSynthesizedStage {
		t.Errorf("worker = %q, want %q", compiled.Worker, defaultWorkerOfSynthesizedStage)
	}
	if len(compiled.Start) != 1 || compiled.Start[0].Target != "respond" {
		t.Errorf("start = %+v, want one edge to respond", compiled.Start)
	}
	stage, ok := compiled.Stages["respond"]
	if !ok {
		t.Fatal("synthesized stage respond is missing")
	}
	if stage.Prompt != defaultPromptOfSynthesizedStage {
		t.Errorf("prompt = %q, want %q", stage.Prompt, defaultPromptOfSynthesizedStage)
	}
	if len(stage.To) != 1 || stage.To[0].Target != "end" {
		t.Errorf("edges = %+v, want one edge to end", stage.To)
	}
}

// TestCompileMissingPromptFile proves a missing prompt file is a compile error.
func TestCompileMissingPromptFile(t *testing.T) {
	_, err := Compile(loadFixture(t, "missing-prompt"))
	if err == nil {
		t.Fatal("expected a compile error for the missing prompt file")
	}
	var ce *CompileError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %T (%v), want *CompileError", err, err)
	}
	if ce.Code != CodeBlueprintInvalid {
		t.Errorf("code = %q, want %q", ce.Code, CodeBlueprintInvalid)
	}
}

// TestCompileInvalidGateTarget proves an x-aegis gate target outside the scope
// is a compile error (design §6).
func TestCompileInvalidGateTarget(t *testing.T) {
	_, err := Compile(loadFixture(t, "bad-gate-target"))
	if err == nil {
		t.Fatal("expected a compile error for the invalid gate target")
	}
	var ce *CompileError
	if !errors.As(err, &ce) {
		t.Fatalf("error = %T (%v), want *CompileError", err, err)
	}
	if ce.Code != CodeBlueprintInvalid {
		t.Errorf("code = %q, want %q", ce.Code, CodeBlueprintInvalid)
	}
}

// TestCompileIsDeterministic proves the same snapshot always compiles to the
// same graph.
func TestCompileIsDeterministic(t *testing.T) {
	snap := loadFixture(t, "stages")
	a, err := Compile(snap)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	b, err := Compile(snap)
	if err != nil {
		t.Fatalf("Compile: %v", err)
	}
	ja, _ := json.Marshal(a)
	jb, _ := json.Marshal(b)
	if string(ja) != string(jb) {
		t.Errorf("two compiles differ:\n%s\n%s", string(ja), string(jb))
	}
}
