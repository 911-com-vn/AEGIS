package definition

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestValidateWarnsAboutSkillFrontmatter(t *testing.T) {
	const allowed, field = WarnSkillAllowedTools, WarnSkillFieldInvalid
	for name, tc := range map[string]struct {
		fields string
		want   []string // "code pointer", on line 4 unless the fields say otherwise
		line   int
	}{
		"plain":                  {"license: MIT\ncompatibility: Needs git\nmetadata:\n  version: \"1.0\"\n", nil, 0},
		"empty fields":           {"license:\ncompatibility:\nmetadata:\n", nil, 0},
		"allowed-tools":          {"allowed-tools: Bash(git:*) Read\n", []string{allowed + " /allowed-tools"}, 4},
		"allowed-tools list":     {"allowed-tools: [Bash]\n", []string{allowed + " /allowed-tools"}, 4},
		"compatibility at limit": {"compatibility: " + strings.Repeat("é", 500) + "\n", nil, 0},
		"compatibility too long": {"compatibility: " + strings.Repeat("é", 501) + "\n", []string{field + " /compatibility"}, 4},
		"compatibility type":     {"compatibility: [git]\n", []string{field + " /compatibility"}, 4},
		"license type":           {"license: 2\n", []string{field + " /license"}, 4},
		"metadata type":          {"metadata: x\n", []string{field + " /metadata"}, 4},
		"metadata value":         {"metadata:\n  author: me\n  version: 1.0\n", []string{field + " /metadata/version"}, 6},
	} {
		for _, path := range []string{"skills/lint/SKILL.md", "workers/foreman/skills/lint/SKILL.md"} {
			t.Run(name+" "+path, func(t *testing.T) {
				res, diags := Validate(fstest.MapFS{
					"factory.yaml":              {Data: []byte("schemaVersion: \"0.2.0\"\nname: f\nrepositories: []\nworkerDefaults: {}\n")},
					"workers/foreman/worker.md": {Data: []byte("---\nworkerRole: foreman\n---\nCoordinate.\n")},
					path:                        {Data: []byte("---\nname: lint\ndescription: Lint the code\n" + tc.fields + "---\nBody.\n")},
				}, Options{})
				if !res.OK {
					t.Fatalf("a skill that loads must stay valid: %v", diags)
				}
				var got []string
				for _, d := range diags {
					got = append(got, d.Code+" "+d.Pointer)
					if d.Path != path || d.Severity != SeverityWarning || d.Line != tc.line {
						t.Errorf("wrong place or severity: %v", d)
					}
				}
				if strings.Join(got, ",") != strings.Join(tc.want, ",") {
					t.Fatalf("got %v, want %v", got, tc.want)
				}
			})
		}
	}
}

func TestValidateRejectsASkillThatCannotLoad(t *testing.T) {
	validate := func(path, content string, opts Options) (*Result, []Diagnostic) {
		return Validate(fstest.MapFS{
			"factory.yaml":              {Data: []byte("schemaVersion: \"0.2.0\"\nname: f\nrepositories: []\nworkerDefaults: {}\n")},
			"workers/foreman/worker.md": {Data: []byte("---\nworkerRole: foreman\n---\nCoordinate.\n")},
			path:                        {Data: []byte(content)},
		}, opts)
	}
	for name, content := range map[string]string{
		"other name":     "---\nname: other\ndescription: d\n---\nx\n",
		"no name":        "---\ndescription: d\n---\nx\n",
		"no description": "---\nname: lint\n---\nx\n",
		"no frontmatter": "x\n",
		"not YAML":       "---\nname: lint\ndescription: d\nallowed-tools: [\n---\nx\n",
		"too large":      "---\nname: lint\ndescription: d\n---\n" + strings.Repeat("x", MaxSkillFileBytes),
	} {
		for _, path := range []string{"skills/lint/SKILL.md", "workers/foreman/skills/lint/SKILL.md"} {
			res, diags := validate(path, content, Options{})
			if res.OK || len(diags) != 1 || diags[0].Code != ErrSkillInvalid || diags[0].Path != path {
				t.Errorf("%s in %s: ok=%v diagnostics=%v", name, path, res.OK, diags)
			}
			if res, diags := validate(path, content, Options{Stored: true}); !res.OK {
				t.Errorf("%s in %s: a definition accepted earlier is now refused: %v", name, path, diags)
			}
		}
	}
}
