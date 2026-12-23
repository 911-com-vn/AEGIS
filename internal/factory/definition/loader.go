package definition

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Load walks fsys (e.g. os.DirFS or fstest.MapFS), enforces tree safety limits,
// and parses the factory definition into a Tree.
func Load(fsys fs.FS) (*Tree, []Diagnostic) {
	return loadFS(fsys, Options{}.withDefaults())
}

func loadFS(fsys fs.FS, opts Options) (*Tree, []Diagnostic) {
	var diags []Diagnostic
	var files []File
	var totalBytes int

	if fsys == nil {
		return nil, []Diagnostic{newError(ErrFactoryYAMLMissing, "factory.yaml", 1, 1, "", "filesystem is nil")}
	}

	err := fs.WalkDir(fsys, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			if p == "." {
				return walkErr
			}
			diags = append(diags, newError(ErrTreePathUnsafe, p, 1, 1, "", fmt.Sprintf("cannot access path: %v", walkErr)))
			return nil
		}
		if p == "." {
			return nil
		}

		// Reject symlinks without following them.
		if d.Type()&fs.ModeSymlink != 0 {
			diags = append(diags, newError(ErrTreeSymlink, p, 1, 1, "", "symlinks are not allowed in factory definition trees"))
			return nil
		}

		if d.IsDir() {
			if p == ".git" || strings.HasPrefix(p, ".git/") {
				return fs.SkipDir
			}
			return nil
		}

		// Validate relative path safety.
		if errMsg := checkSafePath(p); errMsg != "" {
			diags = append(diags, newError(ErrTreePathUnsafe, p, 1, 1, "", errMsg))
			return nil
		}

		// Check file size limit using Info if available, then read bounded.
		if info, infoErr := d.Info(); infoErr == nil {
			if info.Mode()&fs.ModeSymlink != 0 {
				diags = append(diags, newError(ErrTreeSymlink, p, 1, 1, "", "symlinks are not allowed in factory definition trees"))
				return nil
			}
			if info.Size() > int64(opts.MaxFileBytes) {
				diags = append(diags, newError(ErrTreeTooLarge, p, 1, 1, "", fmt.Sprintf("file exceeds max size of %d bytes", opts.MaxFileBytes)))
				return nil
			}
		}

		f, openErr := fsys.Open(p)
		if openErr != nil {
			diags = append(diags, newError(ErrTreePathUnsafe, p, 1, 1, "", fmt.Sprintf("cannot open file: %v", openErr)))
			return nil
		}
		data, readErr := io.ReadAll(io.LimitReader(f, int64(opts.MaxFileBytes)+1))
		_ = f.Close()
		if readErr != nil {
			diags = append(diags, newError(ErrTreePathUnsafe, p, 1, 1, "", fmt.Sprintf("cannot read file: %v", readErr)))
			return nil
		}
		if len(data) > opts.MaxFileBytes {
			diags = append(diags, newError(ErrTreeTooLarge, p, 1, 1, "", fmt.Sprintf("file exceeds max size of %d bytes", opts.MaxFileBytes)))
			return nil
		}

		totalBytes += len(data)
		if totalBytes > opts.MaxTreeBytes {
			diags = append(diags, newError(ErrTreeTooLarge, p, 1, 1, "", fmt.Sprintf("tree exceeds max size of %d bytes", opts.MaxTreeBytes)))
			return nil
		}

		if !utf8.Valid(data) {
			diags = append(diags, newError(ErrFileNotUTF8, p, 1, 1, "", "file content is not valid UTF-8"))
			return nil
		}

		norm := normalizeLF(string(data))
		files = append(files, File{
			Path:      p,
			SHA256:    sha256Hex(norm),
			MediaType: detectMediaType(p),
			Content:   norm,
		})
		return nil
	})
	if err != nil {
		diags = append(diags, newError(ErrFactoryYAMLMissing, "factory.yaml", 1, 1, "", fmt.Sprintf("cannot read tree: %v", err)))
		return nil, diags
	}

	tree, parseDiags := parseFiles(files, opts)
	diags = append(diags, parseDiags...)
	return tree, diags
}

// Parse converts snapshot Files into a Tree (reused by F16+ runtime).
func Parse(files []File) (*Tree, []Diagnostic) {
	return parseFiles(files, Options{}.withDefaults())
}

func parseFiles(inFiles []File, opts Options) (*Tree, []Diagnostic) {
	var diags []Diagnostic

	// Copy, normalize, sort deterministically by path byte order.
	files := make([]File, 0, len(inFiles))
	seen := make(map[string]bool, len(inFiles))
	totalBytes := 0
	for _, f := range inFiles {
		if errMsg := checkSafePath(f.Path); errMsg != "" {
			diags = append(diags, newError(ErrTreePathUnsafe, f.Path, 1, 1, "", errMsg))
			continue
		}
		if !utf8.ValidString(f.Content) {
			diags = append(diags, newError(ErrFileNotUTF8, f.Path, 1, 1, "", "file content is not valid UTF-8"))
			continue
		}
		if len(f.Content) > opts.MaxFileBytes {
			diags = append(diags, newError(ErrTreeTooLarge, f.Path, 1, 1, "", fmt.Sprintf("file exceeds max size of %d bytes", opts.MaxFileBytes)))
			continue
		}
		totalBytes += len(f.Content)
		if totalBytes > opts.MaxTreeBytes {
			diags = append(diags, newError(ErrTreeTooLarge, f.Path, 1, 1, "", fmt.Sprintf("tree exceeds max size of %d bytes", opts.MaxTreeBytes)))
			continue
		}
		if seen[f.Path] {
			continue
		}
		seen[f.Path] = true
		norm := normalizeLF(f.Content)
		mt := f.MediaType
		if mt == "" {
			mt = detectMediaType(f.Path)
		}
		files = append(files, File{
			Path:      f.Path,
			SHA256:    sha256Hex(norm),
			MediaType: mt,
			Content:   norm,
		})
	}
	sort.Slice(files, func(i, j int) bool {
		return files[i].Path < files[j].Path
	})

	tree := &Tree{
		Files:              files,
		Workers:            make(map[string]Worker),
		Automations:        make(map[string]Automation),
		Runners:            make(map[string]Runner),
		Webhooks:           make(map[string]Webhook),
		Scorers:            make(map[string]Scorer),
		BenchmarkSuites:    make(map[string]BenchmarkSuite),
		Imports:            make(map[string]ImportFile),
		Routers:            make(map[string]RouterFile),
		StagePrompts:       make(map[string]string),
		workerDocs:         make(map[string]*parsedDoc),
		automationDocs:     make(map[string]*parsedDoc),
		runnerDocs:         make(map[string]*parsedDoc),
		webhookDocs:        make(map[string]*parsedDoc),
		scorerDocs:         make(map[string]*parsedDoc),
		benchmarkSuiteDocs: make(map[string]*parsedDoc),
		benchmarkTaskDocs:  make(map[string]*parsedDoc),
		importDocs:         make(map[string]*parsedDoc),
		routerDocs:         make(map[string]*parsedDoc),
		filesByPath:        make(map[string]File, len(files)),
	}
	for _, f := range files {
		tree.filesByPath[f.Path] = f
	}

	// L0: Check factory.yaml exists at root.
	factoryFile, hasFactory := tree.filesByPath["factory.yaml"]
	if !hasFactory {
		diags = append(diags, newError(ErrFactoryYAMLMissing, "factory.yaml", 1, 1, "", "missing factory.yaml at definition root"))
	} else {
		doc, yamlDiags := parseYAMLFile("factory.yaml", factoryFile.Content, 0, opts)
		diags = append(diags, yamlDiags...)
		if doc != nil {
			tree.factoryDoc = doc
			if doc.Data != nil {
				if m, ok := doc.Data.(map[string]any); ok {
					if _, ok := m["x-aegis"]; ok {
						tree.HasXAegis = true
					}
				}
			}
			if doc.Node != nil {
				var ff FactoryFile
				if err := decodeFactoryNode(doc.Node, &ff); err != nil {
					diags = append(diags, newError(ErrYAMLSyntax, "factory.yaml", 1, 1, "", err.Error()))
				} else {
					tree.Factory = ff
				}
			}
		}
	}

	// Detect workers/ vs agents/ roots.
	for _, f := range files {
		if strings.HasPrefix(f.Path, "workers/") {
			tree.HasWorkersRoot = true
		} else if strings.HasPrefix(f.Path, "agents/") {
			tree.HasAgentsRoot = true
		}
	}
	if tree.HasWorkersRoot && tree.HasAgentsRoot {
		diags = append(diags, newError(ErrTreeMixedRoots, "agents/", 1, 1, "", "cannot mix workers/ and agents/ in the same factory definition"))
	}

	// Track skills per worker.
	workerSkills := make(map[string][]string)

	// Classify and parse all other files.
	for _, f := range files {
		p := f.Path
		if p == "factory.yaml" {
			continue
		}
		parts := strings.Split(p, "/")

		switch {
		case parts[0] == "stages" && len(parts) == 2 && strings.HasSuffix(parts[1], ".md"):
			tree.StagePrompts[p] = f.Content

		case parts[0] == "skills":
			tree.SkillFiles = append(tree.SkillFiles, p)

		case (parts[0] == "workers" || parts[0] == "agents") && len(parts) >= 3 && parts[2] == "skills":
			tree.SkillFiles = append(tree.SkillFiles, p)
			workerName := parts[1]
			workerSkills[workerName] = append(workerSkills[workerName], p)

		case parts[0] == "workers" && len(parts) == 3 && parts[2] == "worker.md":
			name := parts[1]
			w, doc, wDiags := parseWorkerFile(name, f.Content, p, opts)
			diags = append(diags, wDiags...)
			if doc != nil {
				tree.workerDocs[name] = doc
			}
			tree.Workers[name] = w

		case parts[0] == "agents" && len(parts) == 3 && parts[2] == "agent.md":
			name := parts[1]
			w, doc, wDiags := parseWorkerFile(name, f.Content, p, opts)
			diags = append(diags, wDiags...)
			if doc != nil {
				tree.workerDocs[name] = doc
			}
			tree.Workers[name] = w

		case parts[0] == "automations" && len(parts) == 3 && parts[2] == "automation.md":
			name := parts[1]
			a, doc, aDiags := parseAutomationFile(name, f.Content, p, opts)
			diags = append(diags, aDiags...)
			if doc != nil {
				tree.automationDocs[name] = doc
			}
			tree.Automations[name] = a

		case parts[0] == "runners" && len(parts) == 2 && isYAMLFile(parts[1]):
			name := stripYAMLExt(parts[1])
			r, doc, rDiags := parseRunnerFile(name, f.Content, p, opts)
			diags = append(diags, rDiags...)
			if doc != nil {
				tree.runnerDocs[name] = doc
			}
			tree.Runners[name] = r

		case parts[0] == "webhooks" && len(parts) == 2 && isYAMLFile(parts[1]):
			name := stripYAMLExt(parts[1])
			wh, doc, whDiags := parseWebhookFile(name, f.Content, p, opts)
			diags = append(diags, whDiags...)
			if doc != nil {
				tree.webhookDocs[name] = doc
			}
			tree.Webhooks[name] = wh

		case parts[0] == "scorers" && len(parts) == 3 && parts[2] == "scorer.md":
			slug := parts[1]
			sc, doc, scDiags := parseScorerFile(slug, f.Content, p, opts)
			diags = append(diags, scDiags...)
			if doc != nil {
				tree.scorerDocs[slug] = doc
			}
			tree.Scorers[slug] = sc

		case parts[0] == "benchmarks" && len(parts) == 3 && (parts[2] == "suite.yaml" || parts[2] == "suite.yml"):
			slug := parts[1]
			suite, doc, sDiags := parseBenchmarkSuiteFile(slug, f.Content, p, opts)
			diags = append(diags, sDiags...)
			if doc != nil {
				tree.benchmarkSuiteDocs[slug] = doc
			}
			if existing, ok := tree.BenchmarkSuites[slug]; ok && existing.TaskDefs != nil {
				suite.TaskDefs = existing.TaskDefs
			}
			tree.BenchmarkSuites[slug] = suite

		case parts[0] == "benchmarks" && len(parts) == 4 && parts[2] == "tasks" && isYAMLFile(parts[3]):
			suiteSlug := parts[1]
			taskSlug := stripYAMLExt(parts[3])
			task, doc, tDiags := parseBenchmarkTaskFile(taskSlug, f.Content, p, opts)
			diags = append(diags, tDiags...)
			if doc != nil {
				tree.benchmarkTaskDocs[suiteSlug+"/"+taskSlug] = doc
			}
			suite := tree.BenchmarkSuites[suiteSlug]
			if suite.TaskDefs == nil {
				suite.TaskDefs = make(map[string]BenchmarkTask)
			}
			suite.Slug = suiteSlug
			suite.TaskDefs[taskSlug] = task
			tree.BenchmarkSuites[suiteSlug] = suite

		case parts[0] == "imports" && len(parts) == 2 && isYAMLFile(parts[1]):
			alias := stripYAMLExt(parts[1])
			imp, doc, iDiags := parseImportFile(alias, f.Content, p, opts)
			diags = append(diags, iDiags...)
			if doc != nil {
				tree.importDocs[alias] = doc
			}
			tree.Imports[alias] = imp

		case parts[0] == "routers" && len(parts) == 2 && isYAMLFile(parts[1]):
			if !tree.HasXAegis {
				tree.gatedExtPaths = append(tree.gatedExtPaths, p)
				diags = append(diags, newWarning(WarnExtensionGated, p, 1, 1, "", "routers/ is an AEGIS extension and is ignored because factory.yaml has no x-aegis block"))
				continue
			}
			slug := stripYAMLExt(parts[1])
			rt, doc, rtDiags := parseRouterFile(slug, f.Content, p, opts)
			diags = append(diags, rtDiags...)
			if doc != nil {
				tree.routerDocs[slug] = doc
			}
			tree.Routers[slug] = rt

		case p == "self-improvement/agent.md":
			if !tree.HasXAegis {
				tree.gatedExtPaths = append(tree.gatedExtPaths, p)
				diags = append(diags, newWarning(WarnExtensionGated, p, 1, 1, "", "self-improvement/ is an AEGIS extension and is ignored because factory.yaml has no x-aegis block"))
				continue
			}
			si, doc, siDiags := parseSelfImprovementFile(f.Content, p, opts)
			diags = append(diags, siDiags...)
			tree.selfImpDoc = doc
			tree.SelfImprovement = si

		default:
			diags = append(diags, newWarning(WarnUnknownPath, p, 1, 1, "", "path is not part of the Open Factory Spec v0.2.0 layout"))
		}
	}

	// Attach discovered skill files to workers.
	for name, skills := range workerSkills {
		sort.Strings(skills)
		if w, ok := tree.Workers[name]; ok {
			w.Skills = skills
			tree.Workers[name] = w
		}
	}
	sort.Strings(tree.SkillFiles)

	return tree, diags
}

func checkSafePath(p string) string {
	if p == "" {
		return "empty path"
	}
	if strings.ContainsRune(p, 0) {
		return "path contains NUL byte"
	}
	if strings.Contains(p, "\\") {
		return "path must use forward slashes"
	}
	if strings.HasPrefix(p, "/") || path.IsAbs(p) {
		return "absolute paths are not allowed"
	}
	// Reject Windows drive-letter paths like C:/foo.
	if len(p) >= 2 && p[1] == ':' && ((p[0] >= 'a' && p[0] <= 'z') || (p[0] >= 'A' && p[0] <= 'Z')) {
		return "drive-letter paths are not allowed"
	}
	segs := strings.Split(p, "/")
	for _, s := range segs {
		if s == "" || s == "." || s == ".." {
			return fmt.Sprintf("unsafe path segment %q", s)
		}
	}
	return ""
}

func isYAMLFile(name string) bool {
	return strings.HasSuffix(name, ".yaml") || strings.HasSuffix(name, ".yml")
}

func stripYAMLExt(name string) string {
	if strings.HasSuffix(name, ".yaml") {
		return strings.TrimSuffix(name, ".yaml")
	}
	return strings.TrimSuffix(name, ".yml")
}

func detectMediaType(p string) string {
	switch {
	case strings.HasSuffix(p, ".yaml"), strings.HasSuffix(p, ".yml"):
		return "application/yaml"
	case strings.HasSuffix(p, ".md"):
		return "text/markdown"
	case strings.HasSuffix(p, ".json"):
		return "application/json"
	default:
		return "text/plain"
	}
}

// splitFrontmatter separates leading YAML frontmatter fenced by `---` from markdown body.
// Input must already be LF-normalized.
func splitFrontmatter(content string, optional bool) (fm string, body string, bodyStartLine int, hasFM bool, errCode string, errMsg string) {
	if !strings.HasPrefix(content, "---\n") && content != "---" {
		if optional {
			return "", content, 1, false, "", ""
		}
		return "", "", 1, false, ErrFrontmatterMissing, "file must begin with YAML frontmatter fence '---'"
	}
	if content == "---" {
		return "", "", 1, true, ErrFrontmatterUnclosed, "YAML frontmatter closing fence '---' is missing"
	}
	rest := content[4:] // after "---\n"
	lines := strings.Split(rest, "\n")
	closeIdx := -1
	for i, line := range lines {
		if line == "---" {
			closeIdx = i
			break
		}
	}
	if closeIdx == -1 {
		return "", "", 1, true, ErrFrontmatterUnclosed, "YAML frontmatter closing fence '---' is missing"
	}
	fm = strings.Join(lines[:closeIdx], "\n")
	body = strings.Join(lines[closeIdx+1:], "\n")
	// Line 1: "---", lines 2..(closeIdx+1): frontmatter, line closeIdx+2: "---", body starts closeIdx+3.
	bodyStartLine = closeIdx + 3
	return fm, body, bodyStartLine, true, "", ""
}

func parseYAMLFile(filePath, content string, lineOffset int, opts Options) (*parsedDoc, []Diagnostic) {
	var diags []Diagnostic
	doc := &parsedDoc{
		Path:       filePath,
		LineOffset: lineOffset,
		RawContent: content,
	}
	if strings.TrimSpace(content) == "" {
		doc.Data = map[string]any{}
		return doc, nil
	}

	var root yaml.Node
	dec := yaml.NewDecoder(strings.NewReader(content))
	if err := dec.Decode(&root); err != nil {
		if errors.Is(err, io.EOF) {
			doc.Data = map[string]any{}
			return doc, nil
		}
		line, col := extractYAMLErrorPos(err)
		diags = append(diags, newError(ErrYAMLSyntax, filePath, line+lineOffset, col, "", err.Error()))
		return doc, diags
	}
	// Reject trailing multi-document streams silently? Only check for syntax errors if present.
	var extra yaml.Node
	if err := dec.Decode(&extra); err != nil && !errors.Is(err, io.EOF) {
		line, col := extractYAMLErrorPos(err)
		diags = append(diags, newError(ErrYAMLSyntax, filePath, line+lineOffset, col, "", err.Error()))
		return doc, diags
	}

	if len(root.Content) == 0 {
		doc.Data = map[string]any{}
		return doc, nil
	}
	valNode := root.Content[0]
	doc.Node = valNode

	// Walk AST: reject duplicate mapping keys, check depth and alias/anchor caps.
	var aliasCount int
	walkDiags := checkYAMLNode(filePath, valNode, "", 1, lineOffset, opts, &aliasCount)
	diags = append(diags, walkDiags...)
	if hasErrors(walkDiags) {
		// Still try to build Data for partial checks when safe (no depth/alias explosion).
		for _, d := range walkDiags {
			if d.Code == ErrTreeTooLarge {
				return doc, diags
			}
		}
	}

	data, convErr := yamlNodeToAny(valNode, 0, opts.MaxYAMLDepth)
	if convErr != nil {
		diags = append(diags, newError(ErrTreeTooLarge, filePath, 1+lineOffset, 1, "", convErr.Error()))
		return doc, diags
	}
	doc.Data = data
	return doc, diags
}

func checkYAMLNode(filePath string, n *yaml.Node, pointer string, depth, lineOffset int, opts Options, aliasCount *int) []Diagnostic {
	if n == nil {
		return nil
	}
	var diags []Diagnostic
	if depth > opts.MaxYAMLDepth {
		return []Diagnostic{newError(ErrTreeTooLarge, filePath, n.Line+lineOffset, n.Column, pointer, fmt.Sprintf("YAML nesting depth exceeds limit %d", opts.MaxYAMLDepth))}
	}
	if n.Anchor != "" || n.Kind == yaml.AliasNode {
		*aliasCount++
		if *aliasCount > opts.MaxAliases {
			return []Diagnostic{newError(ErrTreeTooLarge, filePath, n.Line+lineOffset, n.Column, pointer, fmt.Sprintf("YAML anchor/alias count exceeds limit %d", opts.MaxAliases))}
		}
	}

	switch n.Kind {
	case yaml.MappingNode:
		seen := make(map[string]int, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			v := n.Content[i+1]
			keyID := fmt.Sprintf("%d:%s:%s", k.Kind, k.Tag, k.Value)
			ptr := pointer + "/" + escapeJSONPointer(k.Value)
			if prevLine, dup := seen[keyID]; dup {
				diags = append(diags, newError(ErrYAMLDuplicateKey, filePath, k.Line+lineOffset, k.Column, ptr, fmt.Sprintf("duplicate mapping key %q (first defined on line %d)", k.Value, prevLine+lineOffset)))
			} else {
				seen[keyID] = k.Line
			}
			diags = append(diags, checkYAMLNode(filePath, v, ptr, depth+1, lineOffset, opts, aliasCount)...)
		}
	case yaml.SequenceNode:
		for i, item := range n.Content {
			ptr := fmt.Sprintf("%s/%d", pointer, i)
			diags = append(diags, checkYAMLNode(filePath, item, ptr, depth+1, lineOffset, opts, aliasCount)...)
		}
	}
	return diags
}

func yamlNodeToAny(n *yaml.Node, depth, maxDepth int) (any, error) {
	if n == nil {
		return nil, nil
	}
	if depth > maxDepth+2 {
		return nil, fmt.Errorf("YAML nesting depth exceeds limit %d", maxDepth)
	}
	if n.Kind == yaml.AliasNode && n.Alias != nil {
		return yamlNodeToAny(n.Alias, depth+1, maxDepth)
	}
	switch n.Kind {
	case yaml.DocumentNode:
		if len(n.Content) == 0 {
			return nil, nil
		}
		return yamlNodeToAny(n.Content[0], depth, maxDepth)
	case yaml.MappingNode:
		m := make(map[string]any, len(n.Content)/2)
		for i := 0; i+1 < len(n.Content); i += 2 {
			k := n.Content[i]
			v, err := yamlNodeToAny(n.Content[i+1], depth+1, maxDepth)
			if err != nil {
				return nil, err
			}
			m[k.Value] = v
		}
		return m, nil
	case yaml.SequenceNode:
		arr := make([]any, 0, len(n.Content))
		for _, item := range n.Content {
			v, err := yamlNodeToAny(item, depth+1, maxDepth)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case yaml.ScalarNode:
		var out any
		if err := n.Decode(&out); err != nil {
			return n.Value, nil
		}
		return out, nil
	default:
		return nil, nil
	}
}

func extractYAMLErrorPos(err error) (int, int) {
	msg := err.Error()
	// gopkg.in/yaml.v3 formats errors like: "yaml: line 5: ..."
	if idx := strings.Index(msg, "line "); idx >= 0 {
		rest := msg[idx+5:]
		end := 0
		for end < len(rest) && rest[end] >= '0' && rest[end] <= '9' {
			end++
		}
		if end > 0 {
			if n, convErr := strconv.Atoi(rest[:end]); convErr == nil && n > 0 {
				return n, 1
			}
		}
	}
	return 1, 1
}

// escapeJSONPointer escapes a token according to RFC 6901.
func escapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~", "~0")
	s = strings.ReplaceAll(s, "/", "~1")
	return s
}

func unescapeJSONPointer(s string) string {
	s = strings.ReplaceAll(s, "~1", "/")
	s = strings.ReplaceAll(s, "~0", "~")
	return s
}

// lookupNodePos resolves an RFC 6901 JSON Pointer inside doc to a 1-based (line, column).
// Falls back to (1, 1) when the pointer cannot be mapped.
func lookupNodePos(doc *parsedDoc, pointer string) (int, int) {
	if doc == nil || doc.Node == nil {
		return 1, 1
	}
	if pointer == "" || pointer == "/" {
		line := doc.Node.Line + doc.LineOffset
		col := doc.Node.Column
		if line < 1 {
			line = 1
		}
		if col < 1 {
			col = 1
		}
		return line, col
	}
	parts := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	curr := doc.Node
	lastKeyLine, lastKeyCol := curr.Line, curr.Column

	for _, rawPart := range parts {
		tok := unescapeJSONPointer(rawPart)
		if curr.Kind == yaml.AliasNode && curr.Alias != nil {
			curr = curr.Alias
		}
		switch curr.Kind {
		case yaml.MappingNode:
			found := false
			for i := 0; i+1 < len(curr.Content); i += 2 {
				k := curr.Content[i]
				if k.Value == tok {
					lastKeyLine, lastKeyCol = k.Line, k.Column
					curr = curr.Content[i+1]
					found = true
					break
				}
			}
			if !found {
				if curr.Line > 0 {
					return curr.Line + doc.LineOffset, max(curr.Column, 1)
				}
				return max(lastKeyLine+doc.LineOffset, 1), max(lastKeyCol, 1)
			}
		case yaml.SequenceNode:
			idx, err := strconv.Atoi(tok)
			if err != nil || idx < 0 || idx >= len(curr.Content) {
				if curr.Line > 0 {
					return curr.Line + doc.LineOffset, max(curr.Column, 1)
				}
				return 1, 1
			}
			curr = curr.Content[idx]
			lastKeyLine, lastKeyCol = curr.Line, curr.Column
		default:
			if lastKeyLine > 0 {
				return lastKeyLine + doc.LineOffset, max(lastKeyCol, 1)
			}
			return 1, 1
		}
	}

	line := curr.Line + doc.LineOffset
	col := curr.Column
	if line < 1 {
		line = 1
	}
	if col < 1 {
		col = 1
	}
	return line, col
}

// lookupKeyPos resolves a JSON Pointer to the mapping key's (line, col) when possible.
func lookupKeyPos(doc *parsedDoc, pointer string) (int, int) {
	if doc == nil || doc.Node == nil || pointer == "" || pointer == "/" {
		return lookupNodePos(doc, pointer)
	}
	parts := strings.Split(strings.TrimPrefix(pointer, "/"), "/")
	curr := doc.Node
	for i, rawPart := range parts {
		tok := unescapeJSONPointer(rawPart)
		if curr.Kind == yaml.AliasNode && curr.Alias != nil {
			curr = curr.Alias
		}
		if curr.Kind == yaml.MappingNode {
			found := false
			for j := 0; j+1 < len(curr.Content); j += 2 {
				k := curr.Content[j]
				if k.Value == tok {
					if i == len(parts)-1 {
						return max(k.Line+doc.LineOffset, 1), max(k.Column, 1)
					}
					curr = curr.Content[j+1]
					found = true
					break
				}
			}
			if !found {
				return max(curr.Line+doc.LineOffset, 1), max(curr.Column, 1)
			}
		} else if curr.Kind == yaml.SequenceNode {
			idx, err := strconv.Atoi(tok)
			if err != nil || idx < 0 || idx >= len(curr.Content) {
				return max(curr.Line+doc.LineOffset, 1), max(curr.Column, 1)
			}
			curr = curr.Content[idx]
		} else {
			return 1, 1
		}
	}
	return lookupNodePos(doc, pointer)
}

func decodeNodeInto(n *yaml.Node, target any) error {
	if n == nil {
		return nil
	}
	return n.Decode(target)
}

func decodeFactoryNode(n *yaml.Node, ff *FactoryFile) error {
	if n == nil {
		return nil
	}
	// First decode standard fields (ignoring union types handled below).
	type rawFactory struct {
		SchemaVersion  string                    `yaml:"schemaVersion"`
		Name           string                    `yaml:"name"`
		Description    *string                   `yaml:"description"`
		CodeForges     []string                  `yaml:"codeForges"`
		Repositories   []Repository              `yaml:"repositories"`
		Secrets        []string                  `yaml:"secrets"`
		MCPServers     map[string]MCPServerEntry `yaml:"mcpServers"`
		Hooks          []HookSource              `yaml:"hooks"`
		NetworkPolicy  *NetworkPolicy            `yaml:"networkPolicy"`
		CloudProviders map[string]any            `yaml:"cloudProviders"`
		Integrations   []Integration             `yaml:"integrations"`
		Extends        any                       `yaml:"extends"`
		WorkerDefaults *WorkerDefaults           `yaml:"workerDefaults"`
		AgentDefaults  *WorkerDefaults           `yaml:"agentDefaults"`
		ScorerDefaults *ScorerDefaults           `yaml:"scorerDefaults"`
		XAegis         map[string]any            `yaml:"x-aegis"`
	}
	var rf rawFactory
	_ = n.Decode(&rf)
	ff.SchemaVersion = rf.SchemaVersion
	ff.Name = rf.Name
	ff.Description = rf.Description
	ff.CodeForges = rf.CodeForges
	ff.Repositories = rf.Repositories
	ff.Secrets = rf.Secrets
	ff.MCPServers = rf.MCPServers
	ff.Hooks = rf.Hooks
	ff.NetworkPolicy = rf.NetworkPolicy
	ff.CloudProviders = rf.CloudProviders
	ff.Integrations = rf.Integrations
	ff.Extends = rf.Extends
	ff.WorkerDefaults = rf.WorkerDefaults
	ff.AgentDefaults = rf.AgentDefaults
	ff.ScorerDefaults = rf.ScorerDefaults
	ff.XAegis = rf.XAegis

	if bpNode := findMapValue(n, "blueprint"); bpNode != nil && bpNode.Kind == yaml.MappingNode {
		ff.Blueprint = decodeBlueprintNode(bpNode)
	}
	return nil
}

func decodeBlueprintNode(n *yaml.Node) *Blueprint {
	bp := &Blueprint{}
	_ = n.Decode(bp)
	// Manually decode union fields: start and stages.
	if sNode := findMapValue(n, "start"); sNode != nil && sNode.Kind == yaml.MappingNode {
		bp.Start = decodeBlueprintStartNode(sNode)
	}
	if stNode := findMapValue(n, "stages"); stNode != nil && stNode.Kind == yaml.MappingNode {
		bp.Stages = decodeBlueprintStagesNode(stNode)
	}
	return bp
}

func decodeBlueprintStartNode(n *yaml.Node) *BlueprintStart {
	bs := &BlueprintStart{}
	if toNode := findMapValue(n, "to"); toNode != nil {
		bs.To = decodeBlueprintEdgesNode(toNode)
	}
	return bs
}

func decodeBlueprintEdgesNode(n *yaml.Node) BlueprintEdges {
	var e BlueprintEdges
	if n == nil {
		return e
	}
	switch n.Kind {
	case yaml.ScalarNode:
		e.Single = n.Value
	case yaml.SequenceNode:
		var cond []BlueprintEdge
		_ = n.Decode(&cond)
		e.Conditional = cond
	}
	return e
}

func decodeBlueprintStagesNode(n *yaml.Node) map[string]BlueprintStage {
	out := make(map[string]BlueprintStage, len(n.Content)/2)
	for i := 0; i+1 < len(n.Content); i += 2 {
		name := n.Content[i].Value
		val := n.Content[i+1]
		if val.Kind != yaml.MappingNode {
			continue
		}
		var st BlueprintStage
		if dn := findMapValue(val, "displayName"); dn != nil && dn.Kind == yaml.ScalarNode && dn.Tag != "!!null" {
			s := dn.Value
			st.DisplayName = &s
		}
		if desc := findMapValue(val, "description"); desc != nil && desc.Kind == yaml.ScalarNode && desc.Tag != "!!null" {
			s := desc.Value
			st.Description = &s
		}
		if wn := findMapValue(val, "worker"); wn != nil && wn.Kind == yaml.ScalarNode {
			st.Worker = wn.Value
		}
		if ex := findMapValue(val, "extends"); ex != nil {
			v, _ := yamlNodeToAny(ex, 0, DefaultMaxYAMLDepth)
			st.Extends = v
		}
		if in := findMapValue(val, "inputs"); in != nil && in.Kind == yaml.ScalarNode {
			st.Inputs = in.Value
		}
		if o := findMapValue(val, "outputs"); o != nil && o.Kind == yaml.ScalarNode {
			st.Outputs = o.Value
		}
		if p := findMapValue(val, "prompt"); p != nil {
			switch p.Kind {
			case yaml.ScalarNode:
				st.Prompt = &BlueprintPrompt{Inline: p.Value}
			case yaml.MappingNode:
				if f := findMapValue(p, "file"); f != nil && f.Kind == yaml.ScalarNode {
					st.Prompt = &BlueprintPrompt{File: f.Value}
				}
			}
		}
		if gNode := findMapValue(val, "gates"); gNode != nil && gNode.Kind == yaml.MappingNode {
			st.Gates = make(map[string]BlueprintGate, len(gNode.Content)/2)
			for j := 0; j+1 < len(gNode.Content); j += 2 {
				gn := gNode.Content[j].Value
				gv := gNode.Content[j+1]
				var g BlueprintGate
				_ = gv.Decode(&g)
				st.Gates[gn] = g
			}
		}
		if to := findMapValue(val, "to"); to != nil {
			st.To = decodeBlueprintEdgesNode(to)
		}
		if s := findMapValue(val, "start"); s != nil && s.Kind == yaml.MappingNode {
			st.Start = decodeBlueprintStartNode(s)
		}
		if sub := findMapValue(val, "stages"); sub != nil && sub.Kind == yaml.MappingNode {
			st.Stages = decodeBlueprintStagesNode(sub)
		}
		if xa := findMapValue(val, "x-aegis"); xa != nil && xa.Kind == yaml.MappingNode {
			var m map[string]any
			_ = xa.Decode(&m)
			st.XAegis = m
		}
		out[name] = st
	}
	return out
}

func findMapValue(n *yaml.Node, key string) *yaml.Node {
	if n == nil || n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i+1]
		}
	}
	return nil
}

func parseWorkerFile(name, content, filePath string, opts Options) (Worker, *parsedDoc, []Diagnostic) {
	w := Worker{Name: name, Path: filePath, WorkerRole: "custom"}
	fm, body, bodyLine, hasFM, code, msg := splitFrontmatter(content, false)
	if code != "" {
		return w, nil, []Diagnostic{newError(code, filePath, 1, 1, "", msg)}
	}
	w.Body = body
	doc, diags := parseYAMLFile(filePath, fm, 1, opts)
	if doc != nil {
		doc.Body = body
		doc.BodyOffset = bodyLine
		doc.HasFM = hasFM
		if doc.Node != nil {
			var raw struct {
				Extends       any                       `yaml:"extends"`
				Params        map[string]any            `yaml:"params"`
				Description   *string                   `yaml:"description"`
				WorkerRole    *string                   `yaml:"workerRole"`
				SpawnableBy   []string                  `yaml:"spawnableBy"`
				Model         string                    `yaml:"model"`
				Harness       *HarnessConfig            `yaml:"harness"`
				Runner        string                    `yaml:"runner"`
				Secrets       []string                  `yaml:"secrets"`
				MCPServers    map[string]MCPServerEntry `yaml:"mcpServers"`
				RequiredRepos []RepoRef                 `yaml:"requiredRepos"`
				Hooks         []HookSource              `yaml:"hooks"`
				NetworkPolicy *NetworkPolicy            `yaml:"networkPolicy"`
				XAegis        map[string]any            `yaml:"x-aegis"`
			}
			_ = decodeNodeInto(doc.Node, &raw)
			w.Extends = raw.Extends
			w.Params = raw.Params
			if raw.Description != nil {
				w.Description = *raw.Description
			}
			if raw.WorkerRole != nil && *raw.WorkerRole != "" {
				w.WorkerRole = *raw.WorkerRole
			}
			if findMapValue(doc.Node, "spawnableBy") != nil {
				w.HasSpawnable = true
				w.SpawnableBy = raw.SpawnableBy
			}
			w.Model = raw.Model
			w.Harness = raw.Harness
			w.Runner = raw.Runner
			w.Secrets = raw.Secrets
			w.MCPServers = raw.MCPServers
			w.RequiredRepos = raw.RequiredRepos
			w.Hooks = raw.Hooks
			w.NetworkPolicy = raw.NetworkPolicy
			w.XAegis = raw.XAegis
		}
	}
	return w, doc, diags
}

func parseAutomationFile(name, content, filePath string, opts Options) (Automation, *parsedDoc, []Diagnostic) {
	a := Automation{Name: name, Path: filePath}
	fm, body, bodyLine, hasFM, code, msg := splitFrontmatter(content, false)
	if code != "" {
		return a, nil, []Diagnostic{newError(code, filePath, 1, 1, "", msg)}
	}
	a.Body = body
	doc, diags := parseYAMLFile(filePath, fm, 1, opts)
	if doc != nil {
		doc.Body = body
		doc.BodyOffset = bodyLine
		doc.HasFM = hasFM
		if doc.Node != nil {
			var raw struct {
				Extends       any                       `yaml:"extends"`
				DisplayName   *string                   `yaml:"displayName"`
				Enabled       *bool                     `yaml:"enabled"`
				Worker        string                    `yaml:"worker"`
				Stage         string                    `yaml:"stage"`
				Model         string                    `yaml:"model"`
				Harness       *HarnessConfig            `yaml:"harness"`
				Runner        string                    `yaml:"runner"`
				Secrets       []string                  `yaml:"secrets"`
				MCPServers    map[string]MCPServerEntry `yaml:"mcpServers"`
				RequiredRepos []RepoRef                 `yaml:"requiredRepos"`
				Triggers      []AutomationTrigger       `yaml:"triggers"`
				XAegis        map[string]any            `yaml:"x-aegis"`
			}
			_ = decodeNodeInto(doc.Node, &raw)
			a.Extends = raw.Extends
			if raw.DisplayName != nil {
				a.DisplayName = *raw.DisplayName
			}
			a.Enabled = raw.Enabled
			a.Worker = raw.Worker
			a.Stage = raw.Stage
			a.Model = raw.Model
			a.Harness = raw.Harness
			a.Runner = raw.Runner
			a.Secrets = raw.Secrets
			a.MCPServers = raw.MCPServers
			a.RequiredRepos = raw.RequiredRepos
			a.Triggers = raw.Triggers
			a.XAegis = raw.XAegis
		}
	}
	return a, doc, diags
}

func parseRunnerFile(name, content, filePath string, opts Options) (Runner, *parsedDoc, []Diagnostic) {
	r := Runner{Name: name, Path: filePath}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		var raw struct {
			Extends       any            `yaml:"extends"`
			Description   *string        `yaml:"description"`
			SetupCommands []string       `yaml:"setupCommands"`
			InstanceShape map[string]any `yaml:"instanceShape"`
			Capabilities  map[string]any `yaml:"capabilities"`
			Platform      map[string]any `yaml:"platform"`
		}
		_ = decodeNodeInto(doc.Node, &raw)
		r.Extends = raw.Extends
		if raw.Description != nil {
			r.Description = *raw.Description
		}
		r.SetupCommands = raw.SetupCommands
		r.InstanceShape = raw.InstanceShape
		r.Capabilities = raw.Capabilities
		r.Platform = raw.Platform
	}
	return r, doc, diags
}

func parseWebhookFile(name, content, filePath string, opts Options) (Webhook, *parsedDoc, []Diagnostic) {
	wh := Webhook{Name: name, Path: filePath, AuthMode: "token"}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		var raw struct {
			AuthMode         string `yaml:"authMode"`
			SignatureScheme  string `yaml:"signatureScheme"`
			SecretName       string `yaml:"secretName"`
			DeliveryIDHeader string `yaml:"deliveryIdHeader"`
			Enabled          *bool  `yaml:"enabled"`
		}
		_ = decodeNodeInto(doc.Node, &raw)
		if raw.AuthMode != "" {
			wh.AuthMode = raw.AuthMode
		}
		wh.SignatureScheme = raw.SignatureScheme
		wh.SecretName = raw.SecretName
		wh.DeliveryIDHeader = raw.DeliveryIDHeader
		wh.Enabled = raw.Enabled
	}
	return wh, doc, diags
}

func parseScorerFile(slug, content, filePath string, opts Options) (Scorer, *parsedDoc, []Diagnostic) {
	sc := Scorer{Slug: slug, Path: filePath, Output: "classification"}
	fm, body, bodyLine, hasFM, code, msg := splitFrontmatter(content, false)
	if code != "" {
		return sc, nil, []Diagnostic{newError(code, filePath, 1, 1, "", msg)}
	}
	sc.Body = body
	doc, diags := parseYAMLFile(filePath, fm, 1, opts)
	if doc != nil {
		doc.Body = body
		doc.BodyOffset = bodyLine
		doc.HasFM = hasFM
		if doc.Node != nil {
			var raw struct {
				Extends      any                       `yaml:"extends"`
				Name         string                    `yaml:"name"`
				Description  *string                   `yaml:"description"`
				Workers      []string                  `yaml:"workers"`
				Stages       []string                  `yaml:"stages"`
				ScopeMode    string                    `yaml:"scopeMode"`
				Output       string                    `yaml:"output"`
				Labels       []struct {
					Value       string  `yaml:"value"`
					Score       float64 `yaml:"score"`
					Description *string `yaml:"description"`
				} `yaml:"labels"`
				PassingScore *float64                  `yaml:"passingScore"`
				SamplingRate *float64                  `yaml:"samplingRate"`
				Model        string                    `yaml:"model"`
				Runner       string                    `yaml:"runner"`
				Secrets      []string                  `yaml:"secrets"`
				MCPServers   map[string]MCPServerEntry `yaml:"mcpServers"`
				XAegis       map[string]any            `yaml:"x-aegis"`
			}
			_ = decodeNodeInto(doc.Node, &raw)
			sc.Extends = raw.Extends
			sc.Name = raw.Name
			if raw.Description != nil {
				sc.Description = *raw.Description
			}
			sc.Workers = raw.Workers
			sc.Stages = raw.Stages
			sc.ScopeMode = raw.ScopeMode
			if raw.Output != "" {
				sc.Output = raw.Output
			}
			for _, l := range raw.Labels {
				desc := ""
				if l.Description != nil {
					desc = *l.Description
				}
				sc.Labels = append(sc.Labels, ScorerLabel{Value: l.Value, Score: l.Score, Description: desc})
			}
			sc.PassingScore = raw.PassingScore
			sc.SamplingRate = raw.SamplingRate
			sc.Model = raw.Model
			sc.Runner = raw.Runner
			sc.Secrets = raw.Secrets
			sc.MCPServers = raw.MCPServers
			sc.XAegis = raw.XAegis
		}
	}
	return sc, doc, diags
}

func parseBenchmarkSuiteFile(slug, content, filePath string, opts Options) (BenchmarkSuite, *parsedDoc, []Diagnostic) {
	s := BenchmarkSuite{Slug: slug, Path: filePath, TaskDefs: make(map[string]BenchmarkTask)}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		var raw struct {
			Name              string             `yaml:"name"`
			Description       *string            `yaml:"description"`
			Worker            string             `yaml:"worker"`
			Stage             string             `yaml:"stage"`
			ScopeMode         string             `yaml:"scopeMode"`
			CorrectnessScorer *CorrectnessScorer `yaml:"correctnessScorer"`
			Configurations    []struct {
				Name    string `yaml:"name"`
				Workers []struct {
					Worker  string         `yaml:"worker"`
					Model   string         `yaml:"model"`
					Harness *HarnessConfig `yaml:"harness"`
					XAegis  map[string]any `yaml:"x-aegis"`
				} `yaml:"workers"`
				XAegis map[string]any `yaml:"x-aegis"`
			} `yaml:"configurations"`
			Tasks []string `yaml:"tasks"`
		}
		_ = decodeNodeInto(doc.Node, &raw)
		s.Name = raw.Name
		if raw.Description != nil {
			s.Description = *raw.Description
		}
		s.Worker = raw.Worker
		s.Stage = raw.Stage
		s.ScopeMode = raw.ScopeMode
		s.CorrectnessScorer = raw.CorrectnessScorer
		for _, c := range raw.Configurations {
			bc := BenchmarkConfig{Name: c.Name, XAegis: c.XAegis}
			for _, wo := range c.Workers {
				bc.Workers = append(bc.Workers, BenchmarkWorkerOverride{
					Worker:  wo.Worker,
					Model:   wo.Model,
					Harness: wo.Harness,
					XAegis:  wo.XAegis,
				})
			}
			s.Configurations = append(s.Configurations, bc)
		}
		s.Tasks = raw.Tasks
	}
	return s, doc, diags
}

func parseBenchmarkTaskFile(slug, content, filePath string, opts Options) (BenchmarkTask, *parsedDoc, []Diagnostic) {
	t := BenchmarkTask{Slug: slug, Path: filePath}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		var raw struct {
			Title            string   `yaml:"title"`
			Prompt           string   `yaml:"prompt"`
			SuccessCriteria  string   `yaml:"successCriteria"`
			Tags             []string `yaml:"tags"`
			StartingRepoRefs []any    `yaml:"startingRepoRefs"`
		}
		_ = decodeNodeInto(doc.Node, &raw)
		t.Title = raw.Title
		t.Prompt = raw.Prompt
		t.SuccessCriteria = raw.SuccessCriteria
		t.Tags = raw.Tags
		t.StartingRepoRefs = raw.StartingRepoRefs
	}
	return t, doc, diags
}

func parseImportFile(alias, content, filePath string, opts Options) (ImportFile, *parsedDoc, []Diagnostic) {
	imp := ImportFile{Alias: alias, Path: filePath}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		if m, ok := doc.Data.(map[string]any); ok {
			imp.Raw = m
		}
	}
	return imp, doc, diags
}

func parseRouterFile(slug, content, filePath string, opts Options) (RouterFile, *parsedDoc, []Diagnostic) {
	rt := RouterFile{Slug: slug, Path: filePath}
	doc, diags := parseYAMLFile(filePath, content, 0, opts)
	if doc != nil && doc.Node != nil {
		if m, ok := doc.Data.(map[string]any); ok {
			if xa, ok := m["x-aegis"].(map[string]any); ok {
				rt.XAegis = xa
			}
		}
	}
	return rt, doc, diags
}

func parseSelfImprovementFile(content, filePath string, opts Options) (*SelfImprovementAgent, *parsedDoc, []Diagnostic) {
	si := &SelfImprovementAgent{Path: filePath}
	fm, body, bodyLine, hasFM, code, msg := splitFrontmatter(content, true)
	if code != "" {
		return si, nil, []Diagnostic{newError(code, filePath, 1, 1, "", msg)}
	}
	si.Body = body
	if !hasFM {
		return si, &parsedDoc{Path: filePath, Body: body, BodyOffset: bodyLine, RawContent: content}, nil
	}
	doc, diags := parseYAMLFile(filePath, fm, 1, opts)
	if doc != nil {
		doc.Body = body
		doc.BodyOffset = bodyLine
		doc.HasFM = true
		if m, ok := doc.Data.(map[string]any); ok {
			if xa, ok := m["x-aegis"].(map[string]any); ok {
				si.XAegis = xa
			}
		}
	}
	return si, doc, diags
}

// isBlank checks whether a byte slice contains only whitespace.
func isBlank(s string) bool {
	return len(bytes.TrimSpace([]byte(s))) == 0
}
