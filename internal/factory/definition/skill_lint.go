package definition

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// maxSkillCompatibilityRunes is the Agent Skills limit for compatibility.
const maxSkillCompatibilityRunes = 500

// scanSkillFrontmatter reports optional SKILL.md fields that AEGIS ignores or
// that break the Agent Skills format. These are warnings: such skills load, and
// definitions already in use must stay valid. What stops a skill from loading is
// reported by the worker package (E0525).
func scanSkillFrontmatter(t *Tree) []Diagnostic {
	var diags []Diagnostic
	for _, p := range t.SkillFiles {
		parts := strings.Split(p, "/")
		// skills/<name>/SKILL.md or workers/<worker>/skills/<name>/SKILL.md
		if (len(parts) != 3 && len(parts) != 5) || parts[len(parts)-1] != "SKILL.md" || parts[len(parts)-3] != "skills" {
			continue
		}
		fm, _, _, _, code, _ := splitFrontmatter(t.filesByPath[p].Content, false)
		if code != "" {
			continue
		}
		doc, parseDiags := parseYAMLFile(p, fm, 1, Options{}.withDefaults())
		if hasErrors(parseDiags) {
			continue
		}
		fields, _ := doc.Data.(map[string]any)
		warn := func(code, key, msg string) {
			line, col := lookupKeyPos(doc, "/"+key)
			diags = append(diags, newWarning(code, p, line, col, "/"+key, msg))
		}

		if _, ok := fields["allowed-tools"]; ok {
			warn(WarnSkillAllowedTools, "allowed-tools",
				"allowed-tools is ignored: a skill neither grants nor limits tools; restrict the worker instead (x-aegis.profile, or the tool policy)")
		}
		if v := fields["compatibility"]; v != nil {
			if s, ok := v.(string); !ok {
				warn(WarnSkillFieldInvalid, "compatibility", "compatibility must be a string")
			} else if n := utf8.RuneCountInString(s); n > maxSkillCompatibilityRunes {
				warn(WarnSkillFieldInvalid, "compatibility", fmt.Sprintf("compatibility has %d characters, above the limit of %d", n, maxSkillCompatibilityRunes))
			}
		}
		if v := fields["license"]; v != nil {
			if _, ok := v.(string); !ok {
				warn(WarnSkillFieldInvalid, "license", "license must be a string")
			}
		}
		if v := fields["metadata"]; v != nil {
			m, ok := v.(map[string]any)
			if !ok {
				warn(WarnSkillFieldInvalid, "metadata", "metadata must be a map of strings")
			}
			for _, k := range sortedKeys(m) {
				if _, ok := m[k].(string); !ok {
					warn(WarnSkillFieldInvalid, "metadata/"+escapeJSONPointer(k), fmt.Sprintf("metadata %q must be a string; put the value in quotes", k))
				}
			}
		}
	}
	return diags
}
