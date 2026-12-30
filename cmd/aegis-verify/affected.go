package main

import (
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type affectedPlan struct {
	FallbackAll     bool
	GoAll           bool
	GoDirs          []string
	NodeAll         bool
	NodeFiles       []string
	ConsoleAll      bool
	ConsoleFiles    []string
}

func (p affectedPlan) Empty() bool {
	return !p.FallbackAll &&
		!p.GoAll && len(p.GoDirs) == 0 &&
		!p.NodeAll && len(p.NodeFiles) == 0 &&
		!p.ConsoleAll && len(p.ConsoleFiles) == 0
}

func detectChangedFiles() ([]string, bool) {
	if raw := strings.TrimSpace(os.Getenv("AEGIS_CHANGED_FILES")); raw != "" {
		return cleanFileList(strings.Split(raw, "\n")), true
	}
	if err := exec.Command("git", "rev-parse", "--is-inside-work-tree").Run(); err != nil {
		return nil, false
	}
	seen := map[string]struct{}{}
	addLines := func(out []byte) {
		for _, l := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
			l = strings.TrimSpace(l)
			if l != "" {
				seen[filepath.ToSlash(l)] = struct{}{}
			}
		}
	}
	if out, err := exec.Command("git", "diff", "--name-only", "origin/main...HEAD").Output(); err == nil {
		addLines(out)
	} else if out, err := exec.Command("git", "diff", "--name-only", "HEAD").Output(); err == nil {
		addLines(out)
	}
	if out, err := exec.Command("git", "status", "--porcelain").Output(); err == nil {
		for _, l := range strings.Split(strings.ReplaceAll(string(out), "\r\n", "\n"), "\n") {
			if len(l) >= 4 {
				f := strings.TrimSpace(l[3:])
				if idx := strings.LastIndex(f, " -> "); idx >= 0 {
					f = strings.TrimSpace(f[idx+4:])
				}
				if f != "" {
					seen[filepath.ToSlash(f)] = struct{}{}
				}
			}
		}
	}
	res := make([]string, 0, len(seen))
	for f := range seen {
		res = append(res, f)
	}
	sort.Strings(res)
	return res, true
}

func cleanFileList(raw []string) []string {
	seen := map[string]struct{}{}
	var out []string
	for _, s := range raw {
		f := strings.TrimSpace(strings.ReplaceAll(s, "\\", "/"))
		f = strings.TrimPrefix(f, "./")
		if f == "" {
			continue
		}
		if _, ok := seen[f]; !ok {
			seen[f] = struct{}{}
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func planAffected(files []string) affectedPlan {
	var p affectedPlan
	goDirSet := map[string]struct{}{}
	nodeSet := map[string]struct{}{}
	consoleSet := map[string]struct{}{}

	for _, f := range files {
		switch {
		case f == "go.mod" || f == "go.sum" || strings.HasPrefix(f, "db/migrations/"):
			p.GoAll = true
		case strings.HasSuffix(f, ".go"):
			dir := path.Dir(f)
			if dir == "." {
				goDirSet["."] = struct{}{}
			} else {
				goDirSet["./"+dir] = struct{}{}
			}
		case f == "node-daemon/package.json" || f == "node-daemon/package-lock.json":
			p.NodeAll = true
		case strings.HasPrefix(f, "node-daemon/"):
			nodeSet[f] = struct{}{}
		case strings.HasPrefix(f, "tests/") && strings.HasSuffix(f, ".mjs"):
			p.NodeAll = true
		case f == "admin-console/package.json" || f == "admin-console/pnpm-lock.yaml" ||
			f == "admin-console/tsconfig.json" || f == "admin-console/vitest.config.ts" ||
			f == "admin-console/vite.config.ts" || f == "admin-console/tests/unit/setup.ts":
			p.ConsoleAll = true
		case strings.HasPrefix(f, "admin-console/"):
			consoleSet[strings.TrimPrefix(f, "admin-console/")] = struct{}{}
		}
	}

	for d := range goDirSet {
		p.GoDirs = append(p.GoDirs, d)
	}
	sort.Strings(p.GoDirs)
	for f := range nodeSet {
		p.NodeFiles = append(p.NodeFiles, f)
	}
	sort.Strings(p.NodeFiles)
	for f := range consoleSet {
		p.ConsoleFiles = append(p.ConsoleFiles, f)
	}
	sort.Strings(p.ConsoleFiles)
	return p
}

// expandAffectedGoPackages uses `go list` to include direct changed packages
// plus packages that directly import them (1-hop reverse dependencies).
// Falls back to direct packages on any error, or `./...` if >24 packages.
func expandAffectedGoPackages(changedDirs []string, modPrefix string) []string {
	if len(changedDirs) == 0 {
		return nil
	}
	existing := make([]string, 0, len(changedDirs))
	for _, d := range changedDirs {
		if st, err := os.Stat(d); err == nil && st.IsDir() {
			existing = append(existing, d)
		}
	}
	if len(existing) == 0 {
		return []string{"./..."}
	}
	// Resolve module path if not provided.
	if modPrefix == "" {
		if out, err := exec.Command("go", "list", "-m").Output(); err == nil {
			modPrefix = strings.TrimSpace(string(out))
		}
	}
	if modPrefix == "" {
		return existing
	}

	changedImportPaths := map[string]struct{}{}
	for _, d := range existing {
		rel := strings.TrimPrefix(d, "./")
		if rel == "." || rel == "" {
			changedImportPaths[modPrefix] = struct{}{}
		} else {
			changedImportPaths[modPrefix+"/"+rel] = struct{}{}
		}
	}

	out, err := exec.Command("go", "list", "-f", `{{.ImportPath}}|{{join .Imports ","}}|{{join .TestImports ","}}|{{join .XTestImports ","}}`, "./...").Output()
	if err != nil {
		return existing
	}
	affected := computeReverseAffectedGoPkgs(string(out), modPrefix, changedImportPaths)
	if len(affected) == 0 {
		return existing
	}
	if len(affected) > 24 {
		return []string{"./..."}
	}
	return affected
}

func computeReverseAffectedGoPkgs(goListOut, modPrefix string, changedImportPaths map[string]struct{}) []string {
	resultSet := map[string]struct{}{}
	toRel := func(imp string) string {
		if imp == modPrefix {
			return "."
		}
		return "./" + strings.TrimPrefix(imp, modPrefix+"/")
	}
	for imp := range changedImportPaths {
		resultSet[toRel(imp)] = struct{}{}
	}
	for _, line := range strings.Split(strings.ReplaceAll(goListOut, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 4 {
			continue
		}
		pkg := parts[0]
		allDeps := parts[1] + "," + parts[2] + "," + parts[3]
		for _, dep := range strings.Split(allDeps, ",") {
			if _, hit := changedImportPaths[dep]; hit {
				resultSet[toRel(pkg)] = struct{}{}
				break
			}
		}
	}
	res := make([]string, 0, len(resultSet))
	for r := range resultSet {
		res = append(res, r)
	}
	sort.Strings(res)
	return res
}

var reNodeImport = regexp.MustCompile(`(?:from\s+['"]|import\s*\(\s*['"]|import\s+['"])([^'"]+\.mjs)['"]`)

// selectAffectedNodeTests maps modified node-daemon/*.mjs files to affected
// node-daemon/test-fixtures/*_test.mjs files using static ESM import matching.
func selectAffectedNodeTests(changedNodeFiles []string) []string {
	fixtures, err := filepath.Glob("node-daemon/test-fixtures/*_test.mjs")
	if err != nil || len(fixtures) == 0 {
		return nil
	}
	changedBasenames := map[string]struct{}{}
	directTests := map[string]struct{}{}
	for _, f := range changedNodeFiles {
		norm := filepath.ToSlash(f)
		if strings.HasSuffix(norm, "_test.mjs") {
			directTests[norm] = struct{}{}
		} else {
			changedBasenames[path.Base(norm)] = struct{}{}
		}
	}
	selected := map[string]struct{}{}
	for t := range directTests {
		if _, err := os.Stat(t); err == nil {
			selected[t] = struct{}{}
		}
	}
	if len(changedBasenames) > 0 {
		for _, tf := range fixtures {
			data, err := os.ReadFile(tf)
			if err != nil {
				continue
			}
			normTF := filepath.ToSlash(tf)
			matches := reNodeImport.FindAllStringSubmatch(string(data), -1)
			for _, m := range matches {
				if _, ok := changedBasenames[path.Base(m[1])]; ok {
					selected[normTF] = struct{}{}
					break
				}
			}
		}
	}
	if len(selected) == 0 {
		// Safe fallback: if changed a helper imported transitively, run all node unit tests.
		out := make([]string, 0, len(fixtures))
		for _, f := range fixtures {
			out = append(out, filepath.ToSlash(f))
		}
		sort.Strings(out)
		return out
	}
	out := make([]string, 0, len(selected))
	for s := range selected {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}
