package knowledge

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// DF-07: Hierarchical Parent-Child & QA chunking (inspired by Dify
// core/rag/index_processor/processor/parent_child_index_processor.py).

const (
	ChunkKindParent = "parent"
	ChunkKindChild  = "child"
	ChunkKindQA     = "qa"

	ParentModeParagraph = "paragraph"
	ParentModeFullDoc   = "full_doc"
)

// ChunkOptions controls how a document is split into parent/child or QA chunks.
type ChunkOptions struct {
	ParentMode     string // paragraph | full_doc
	ParentMaxChars int
	ChildMaxChars  int
	ChildOverlap   int
	MaxPreview     int
}

func (o ChunkOptions) withDefaults() ChunkOptions {
	if o.ParentMode == "" {
		o.ParentMode = ParentModeParagraph
	}
	if o.ParentMaxChars <= 0 {
		o.ParentMaxChars = 2400
	}
	if o.ChildMaxChars <= 0 {
		o.ChildMaxChars = 600
	}
	if o.ChildOverlap < 0 || o.ChildOverlap >= o.ChildMaxChars {
		o.ChildOverlap = 80
	}
	return o
}

// Chunk represents one parent, child, or QA slice derived from a document.
type Chunk struct {
	Ordinal       int
	ParentOrdinal int // -1 for parent/qa chunks
	Kind          string
	HeadingPath   string
	Body          string
	TokenCount    int
}

// OutlineNode represents one Markdown heading extracted for get_document_outline.
type OutlineNode struct {
	Level   int    `json:"level"`
	Title   string `json:"title"`
	Ordinal int    `json:"ordinal"`
	Path    string `json:"path"`
}

// DocHash returns a stable SHA-256 hex digest for document deduplication.
func DocHash(content string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(content)))
	return hex.EncodeToString(sum[:])
}

// SplitParentChild splits raw text into parent chunks (paragraphs or full doc)
// and smaller overlapping child chunks for precise vector/FTS matching.
func SplitParentChild(content string, opts ChunkOptions) []Chunk {
	opts = opts.withDefaults()
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	var parentTexts []string
	var parentHeadings []string

	if opts.ParentMode == ParentModeFullDoc {
		parentTexts = []string{trimmed}
		parentHeadings = []string{firstHeading(trimmed)}
	} else {
		blocks := splitMarkdownSections(trimmed, opts.ParentMaxChars)
		for _, b := range blocks {
			if strings.TrimSpace(b.text) != "" {
				parentTexts = append(parentTexts, b.text)
				parentHeadings = append(parentHeadings, b.headingPath)
			}
		}
	}

	var out []Chunk
	ord := 0
	for i, pText := range parentTexts {
		if opts.MaxPreview > 0 && i >= opts.MaxPreview {
			break
		}
		pOrd := ord
		out = append(out, Chunk{
			Ordinal:       pOrd,
			ParentOrdinal: -1,
			Kind:          ChunkKindParent,
			HeadingPath:   parentHeadings[i],
			Body:          pText,
			TokenCount:    tokenCount(pText),
		})
		ord++
		for _, cText := range sliceWithOverlap(pText, opts.ChildMaxChars, opts.ChildOverlap) {
			out = append(out, Chunk{
				Ordinal:       ord,
				ParentOrdinal: pOrd,
				Kind:          ChunkKindChild,
				HeadingPath:   parentHeadings[i],
				Body:          cText,
				TokenCount:    tokenCount(cText),
			})
			ord++
		}
	}
	return out
}

// SplitQA splits Q:/A: (or Question:/Answer:) formatted content into QA chunks (DF-07).
func SplitQA(content string) []Chunk {
	trimmed := strings.TrimSpace(content)
	if trimmed == "" {
		return nil
	}
	blocks := strings.Split(trimmed, "\n\n")
	var out []Chunk
	ord := 0
	for _, raw := range blocks {
		b := strings.TrimSpace(raw)
		if b == "" {
			continue
		}
		lower := strings.ToLower(b)
		if !(strings.HasPrefix(lower, "q:") || strings.HasPrefix(lower, "question:")) {
			continue
		}
		out = append(out, Chunk{
			Ordinal:       ord,
			ParentOrdinal: -1,
			Kind:          ChunkKindQA,
			Body:          b,
			TokenCount:    tokenCount(b),
		})
		ord++
	}
	return out
}

// ExtractOutline scans Markdown headings into a structured outline tree.
func ExtractOutline(content string) []OutlineNode {
	lines := strings.Split(content, "\n")
	stack := make([]string, 0, 6)
	var out []OutlineNode
	for i, raw := range lines {
		line := strings.TrimSpace(raw)
		if !strings.HasPrefix(line, "#") {
			continue
		}
		level := 0
		for level < len(line) && line[level] == '#' {
			level++
		}
		if level == 0 || level > 6 || level >= len(line) || line[level] != ' ' {
			continue
		}
		title := strings.TrimSpace(line[level:])
		if title == "" {
			continue
		}
		if level-1 < len(stack) {
			stack = stack[:level-1]
		}
		stack = append(stack, title)
		out = append(out, OutlineNode{
			Level:   level,
			Title:   title,
			Ordinal: i,
			Path:    strings.Join(stack, " > "),
		})
	}
	return out
}

type mdSection struct {
	headingPath string
	text        string
}

func splitMarkdownSections(content string, maxChars int) []mdSection {
	lines := strings.Split(content, "\n")
	var stack []string
	var sections []mdSection
	var buf strings.Builder
	curPath := ""

	flush := func() {
		txt := strings.TrimSpace(buf.String())
		if txt == "" {
			buf.Reset()
			return
		}
		for _, part := range sliceWithOverlap(txt, maxChars, 0) {
			sections = append(sections, mdSection{headingPath: curPath, text: part})
		}
		buf.Reset()
	}

	for _, raw := range lines {
		trimmed := strings.TrimSpace(raw)
		if strings.HasPrefix(trimmed, "#") {
			level := 0
			for level < len(trimmed) && trimmed[level] == '#' {
				level++
			}
			if level >= 1 && level <= 6 && level < len(trimmed) && trimmed[level] == ' ' {
				flush()
				title := strings.TrimSpace(trimmed[level:])
				if level-1 < len(stack) {
					stack = stack[:level-1]
				}
				stack = append(stack, title)
				curPath = strings.Join(stack, " > ")
			}
		}
		buf.WriteString(raw)
		buf.WriteByte('\n')
		if buf.Len() >= maxChars {
			flush()
		}
	}
	flush()
	return sections
}

func sliceWithOverlap(text string, maxChars, overlap int) []string {
	runes := []rune(strings.TrimSpace(text))
	if len(runes) == 0 {
		return nil
	}
	if len(runes) <= maxChars {
		return []string{string(runes)}
	}
	step := maxChars - overlap
	if step <= 0 {
		step = maxChars
	}
	var parts []string
	for start := 0; start < len(runes); start += step {
		end := start + maxChars
		if end > len(runes) {
			end = len(runes)
		}
		part := strings.TrimSpace(string(runes[start:end]))
		if part != "" {
			parts = append(parts, part)
		}
		if end == len(runes) {
			break
		}
	}
	return parts
}

func firstHeading(content string) string {
	nodes := ExtractOutline(content)
	if len(nodes) == 0 {
		return ""
	}
	return nodes[0].Path
}
