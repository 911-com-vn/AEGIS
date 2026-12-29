package definition

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"gopkg.in/yaml.v3"
)

// Skill format limits (F17 §6, Agent Skills SKILL.md).
const (
	// MaxSkillFileBytes is the maximum accepted size of one SKILL.md file.
	MaxSkillFileBytes = 64 * 1024
	// MaxSkillNameBytes is the Agent Skills limit for frontmatter name.
	MaxSkillNameBytes = 64
	// MaxSkillDescriptionRunes is the Agent Skills limit for description.
	MaxSkillDescriptionRunes = 1024
)

var skillNameRe = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// SkillDoc is what a worker uses of a SKILL.md.
type SkillDoc struct {
	Name, Description, Body string
}

// skillDir returns the directory of a skill for the path of its SKILL.md, or "":
// skills/<name>/SKILL.md or workers/<worker>/skills/<name>/SKILL.md.
func skillDir(path string) string {
	parts := strings.Split(path, "/")
	if (len(parts) != 3 && len(parts) != 5) || parts[len(parts)-1] != "SKILL.md" || parts[len(parts)-3] != "skills" {
		return ""
	}
	return parts[len(parts)-2]
}

// validateSkills reports every SKILL.md that would stop a worker from starting.
func validateSkills(t *Tree) []Diagnostic {
	var diags []Diagnostic
	for _, p := range t.SkillFiles {
		dir := skillDir(p)
		if dir == "" {
			continue
		}
		content := t.filesByPath[p].Content
		_, field, err := ParseSkill(content, dir)
		if err == nil {
			continue
		}
		line, col, ptr := 1, 1, ""
		if field != "" {
			ptr = "/" + field
			if fm, _, ok := splitSkillFrontmatter(content); ok {
				if doc, parseDiags := parseYAMLFile(p, fm, 1, Options{}.withDefaults()); !hasErrors(parseDiags) {
					line, col = lookupKeyPos(doc, ptr)
				}
			}
		}
		diags = append(diags, newError(ErrSkillInvalid, p, line, col, ptr, fmt.Sprintf("skill %q: %v", dir, err)))
	}
	return diags
}

// splitSkillFrontmatter separates leading YAML frontmatter from the Markdown
// body. Content is LF-normalized by the F15 parser. The body is everything
// after the closing fence line, byte for byte.
func splitSkillFrontmatter(content string) (fm, body string, ok bool) {
	if !strings.HasPrefix(content, "---\n") {
		return "", "", false
	}
	rest := content[4:]
	lines := strings.Split(rest, "\n")
	closeIdx := -1
	for i, line := range lines {
		if line == "---" {
			closeIdx = i
			break
		}
	}
	if closeIdx < 0 {
		return "", "", false
	}
	fm = strings.Join(lines[:closeIdx], "\n")
	body = strings.Join(lines[closeIdx+1:], "\n")
	return fm, body, true
}

// ParseSkill reads one SKILL.md of the directory dir (F17 §6): <= 64 KiB,
// frontmatter with name (matching directory, Agent Skills pattern, <= 64 chars)
// and description (1..1024 characters). allowed-tools is intentionally ignored:
// it never grants tool permissions. The factory validator warns about it and
// about malformed optional fields (W0531, W0532). field names the frontmatter
// field that is wrong, if it is one.
func ParseSkill(content, dir string) (doc SkillDoc, field string, err error) {
	if len(content) > MaxSkillFileBytes {
		return doc, "", fmt.Errorf("file is %d bytes, above the %d byte limit", len(content), MaxSkillFileBytes)
	}
	fm, body, ok := splitSkillFrontmatter(content)
	if !ok {
		return doc, "", fmt.Errorf("missing or unclosed YAML frontmatter fence '---'")
	}
	var meta struct {
		Name          string `yaml:"name"`
		Description   string `yaml:"description"`
		License       any    `yaml:"license"`
		Compatibility any    `yaml:"compatibility"`
		Metadata      any    `yaml:"metadata"`
		AllowedTools  any    `yaml:"allowed-tools"`
	}
	if err := yaml.Unmarshal([]byte(fm), &meta); err != nil {
		return doc, "", fmt.Errorf("invalid frontmatter YAML: %v", err)
	}
	name, desc := meta.Name, strings.TrimSpace(meta.Description)
	switch {
	case name == "":
		return doc, "name", fmt.Errorf("frontmatter name is required")
	case len(name) > MaxSkillNameBytes:
		return doc, "name", fmt.Errorf("name %q exceeds %d characters", name, MaxSkillNameBytes)
	case !skillNameRe.MatchString(name):
		return doc, "name", fmt.Errorf("name %q must match %s", name, skillNameRe.String())
	case name != dir:
		return doc, "name", fmt.Errorf("name %q must equal its directory name %q", name, dir)
	case desc == "":
		return doc, "description", fmt.Errorf("frontmatter description is required")
	case utf8.RuneCountInString(meta.Description) > MaxSkillDescriptionRunes:
		return doc, "description", fmt.Errorf("description exceeds %d characters", MaxSkillDescriptionRunes)
	}
	return SkillDoc{Name: name, Description: desc, Body: body}, "", nil
}
