package templates

import (
	"testing"
	"testing/fstest"

	"github.com/aegis/aegis/internal/factory/blueprint"
	"github.com/aegis/aegis/internal/factory/definition"
)

func TestEveryTemplateValidatesAndCompiles(t *testing.T) {
	for _, tpl := range List() {
		rendered, err := Render(tpl.ID, "acme/app.web")
		if err != nil {
			t.Fatal(err)
		}
		fsys := fstest.MapFS{}
		var snap definition.Snapshot
		for _, f := range rendered {
			fsys[f.Path] = &fstest.MapFile{Data: f.Content}
			snap.Files = append(snap.Files, definition.File{Path: f.Path, Content: string(f.Content)})
		}
		res, diags := definition.Validate(fsys, definition.Options{})
		if !res.OK || len(diags) != 0 {
			t.Fatalf("%s: %v", tpl.ID, diags)
		}
		if _, err := blueprint.Compile(snap); err != nil {
			t.Fatalf("%s: %v", tpl.ID, err)
		}
	}
}

func TestRenderRefusesUnsafeInput(t *testing.T) {
	for _, repo := range []string{"", "acme", "acme/app\nx-aegis: {}", "a b/c", "../x"} {
		if _, err := Render("bug-fix", repo); err != ErrRepository {
			t.Errorf("%q: %v", repo, err)
		}
	}
	if _, err := Render("../bug-fix", "a/b"); err != ErrUnknown {
		t.Errorf("unknown template: %v", err)
	}
}

func TestAegisSelfIncludesSecurityReviewerWorkerAndSkill(t *testing.T) {
	rendered, err := Render("aegis-self", "911-com-vn/AEGIS")
	if err != nil {
		t.Fatalf("render aegis-self: %v", err)
	}
	byPath := map[string]string{}
	var snap definition.Snapshot
	for _, f := range rendered {
		byPath[f.Path] = string(f.Content)
		snap.Files = append(snap.Files, definition.File{Path: f.Path, Content: string(f.Content)})
	}
	for _, want := range []string{
		"workers/security-reviewer/worker.md",
		"workers/security-reviewer/skills/security-audit/SKILL.md",
		"automations/scan-security/automation.md",
	} {
		if _, ok := byPath[want]; !ok {
			t.Fatalf("aegis-self missing expected file %q", want)
		}
	}
	compiled, err := blueprint.Compile(snap)
	if err != nil {
		t.Fatalf("compile aegis-self: %v", err)
	}
	st, ok := compiled.Stages["security_scan"]
	if !ok {
		t.Fatal("aegis-self blueprint missing security_scan stage")
	}
	if st.Worker != "security-reviewer" {
		t.Fatalf("security_scan worker = %q, want security-reviewer", st.Worker)
	}
}
