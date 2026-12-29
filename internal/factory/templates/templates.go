// Package templates holds the factory definitions shipped with the gateway.
package templates

import (
	"bytes"
	"embed"
	"fmt"
	"io/fs"
	"regexp"
	"strings"
)

//go:embed files
var files embed.FS

// Template is one starting point for a new factory.
type Template struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
}

// File is one definition file of a rendered template.
type File struct {
	Path    string
	Content []byte
}

var all = []Template{
	{ID: "spec-implement-review", Name: "Spec, implement, review", Description: "A specification a human signs off, then implementation and blind review until the review passes."},
	{ID: "bug-fix", Name: "Bug fix", Description: "Reproduce with a failing test, fix within an insertions budget, and verify with a blind reviewer."},
	{ID: "issue-triage", Name: "Issue triage", Description: "Classify an issue and propose the next step without changing code."},
	{ID: "plan-and-work", Name: "Plan and work", Description: "A planner splits the work item into at most 5 tasks, a worker does them one at a time until none is left, and a blind reviewer checks the whole."},
	{ID: "night-shift-queue", Name: "Night-shift queue", Description: "Overnight autonomous factory with harness verification, insertions diff cap, forbidden paths, and blind fresh-eyes review."},
	{ID: "aegis-self", Name: "AEGIS maintains AEGIS", Description: "Repairs a red main branch and issues labelled \"aegis\" in the AEGIS repository, proves the fix in a sandbox and opens a draft pull request. Needs the aegis-worker-dev image."},
	{ID: "weekly-gardening", Name: "Weekly gardening", Description: "Scheduled read-only scan against docs/architecture.md and docs/style.md that proposes up to 5 small cleanup tickets without editing code."},
}

// List returns the shipped templates.
func List() []Template { return append([]Template(nil), all...) }

// Owner and name end up unquoted in YAML, so only forge-safe characters pass.
var repoRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]{0,38}/[A-Za-z0-9_][A-Za-z0-9_.-]{0,99}$`)

// Render returns the files of a template for the repository "owner/name".
func Render(id, repository string) ([]File, error) {
	known := false
	for _, t := range all {
		known = known || t.ID == id
	}
	if !known {
		return nil, ErrUnknown
	}
	if !repoRE.MatchString(repository) {
		return nil, ErrRepository
	}
	owner, name, _ := strings.Cut(repository, "/")
	root := "files/" + id + "/"
	var out []File
	err := fs.WalkDir(files, "files/"+id, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		raw, err := files.ReadFile(path)
		if err != nil {
			return err
		}
		raw = bytes.ReplaceAll(raw, []byte("{{repo_owner}}"), []byte(`"`+owner+`"`))
		raw = bytes.ReplaceAll(raw, []byte("{{repo_name}}"), []byte(`"`+name+`"`))
		raw = bytes.ReplaceAll(raw, []byte("{{repo}}"), []byte(repository))
		out = append(out, File{Path: strings.TrimPrefix(path, root), Content: raw})
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("template %s: %w", id, err)
	}
	return out, nil
}

var (
	// ErrUnknown marks a template id that is not shipped.
	ErrUnknown = fmt.Errorf("unknown factory template")
	// ErrRepository marks a repository that is not "owner/name".
	ErrRepository = fmt.Errorf("repository must be owner/name")
)
