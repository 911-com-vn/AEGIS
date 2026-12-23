package definition

import (
	"strings"
	"testing"
	"testing/fstest"
)

func TestLoadTreeSafetyAndLimits(t *testing.T) {
	t.Run("missing factory.yaml", func(t *testing.T) {
		fsys := fstest.MapFS{}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrFactoryYAMLMissing)
	})

	t.Run("unsafe path via Parse", func(t *testing.T) {
		_, diags := Parse([]File{
			{Path: "../escape.yaml", Content: "a: 1\n"},
			{Path: "factory.yaml", Content: "schemaVersion: \"0.2.0\"\n"},
		})
		assertHasCode(t, diags, ErrTreePathUnsafe)
	})

	t.Run("invalid utf8", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml": {Data: []byte{0xff, 0xfe, 0xfd}},
		}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrFileNotUTF8)
	})

	t.Run("file too large", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml": {Data: []byte(strings.Repeat("a", DefaultMaxFileBytes+10))},
		}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrTreeTooLarge)
	})

	t.Run("mixed workers and agents roots", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml":            {Data: []byte("schemaVersion: \"0.2.0\"\nname: x\nrepositories: []\nworkerDefaults: {}\n")},
			"workers/lead/worker.md":  {Data: []byte("---\nworkerRole: foreman\n---\nhello\n")},
			"agents/other/agent.md":   {Data: []byte("---\nworkerRole: custom\n---\nhello\n")},
		}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrTreeMixedRoots)
	})

	t.Run("duplicate yaml key", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml": {Data: []byte("schemaVersion: \"0.2.0\"\nname: a\nname: b\n")},
		}
		_, diags := Load(fsys)
		d := assertHasCode(t, diags, ErrYAMLDuplicateKey)
		if d.Line != 3 {
			t.Fatalf("expected duplicate key on line 3, got %d (%+v)", d.Line, d)
		}
	})

	t.Run("frontmatter missing and unclosed", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml":             {Data: []byte("schemaVersion: \"0.2.0\"\nname: x\nrepositories: []\nworkerDefaults: {}\n")},
			"workers/nofm/worker.md":   {Data: []byte("just body no fence\n")},
			"workers/openfm/worker.md": {Data: []byte("---\nworkerRole: foreman\nno closing fence\n")},
		}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrFrontmatterMissing)
		assertHasCode(t, diags, ErrFrontmatterUnclosed)
	})

	t.Run("yaml syntax error", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml": {Data: []byte("schemaVersion: \"0.2.0\"\nname: [unclosed\n")},
		}
		_, diags := Load(fsys)
		assertHasCode(t, diags, ErrYAMLSyntax)
	})

	t.Run("agents legacy normalized", func(t *testing.T) {
		fsys := fstest.MapFS{
			"factory.yaml":          {Data: []byte("schemaVersion: \"0.2.0\"\nname: x\nrepositories: []\nworkerDefaults: {}\n")},
			"agents/lead/agent.md":  {Data: []byte("---\nworkerRole: foreman\n---\nhello\n")},
		}
		tree, diags := Load(fsys)
		if hasErrors(diags) {
			t.Fatalf("unexpected errors: %+v", diags)
		}
		if !tree.HasAgentsRoot || tree.HasWorkersRoot {
			t.Fatalf("expected HasAgentsRoot=true, HasWorkersRoot=false")
		}
		if _, ok := tree.Workers["lead"]; !ok {
			t.Fatalf("expected normalized worker 'lead'")
		}
	})
}

func assertHasCode(t *testing.T, diags []Diagnostic, code string) Diagnostic {
	t.Helper()
	for _, d := range diags {
		if d.Code == code {
			return d
		}
	}
	t.Fatalf("expected diagnostic code %s, got: %+v", code, diags)
	return Diagnostic{}
}

func assertNoCode(t *testing.T, diags []Diagnostic, code string) {
	t.Helper()
	for _, d := range diags {
		if d.Code == code {
			t.Fatalf("did not expect diagnostic code %s, got: %+v", code, d)
		}
	}
}
