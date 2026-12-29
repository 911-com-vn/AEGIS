package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"gopkg.in/yaml.v3"

	"github.com/aegis/aegis/internal/factory/definition"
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

// skillStopwords are ignored when matching description tokens against the
// stage prompt and work item text.
var skillStopwords = map[string]bool{
	"a": true, "about": true, "above": true, "after": true, "again": true, "against": true,
	"all": true, "also": true, "am": true, "an": true, "and": true, "any": true, "are": true,
	"as": true, "at": true, "be": true, "because": true, "been": true, "before": true,
	"being": true, "below": true, "between": true, "both": true, "but": true, "by": true,
	"can": true, "could": true, "did": true, "do": true, "does": true, "doing": true,
	"done": true, "down": true, "during": true, "each": true, "else": true, "every": true,
	"few": true, "for": true, "from": true, "further": true, "had": true, "has": true,
	"have": true, "having": true, "her": true, "here": true, "hers": true, "him": true,
	"his": true, "how": true, "if": true, "in": true, "into": true, "is": true, "it": true,
	"its": true, "just": true, "may": true, "might": true, "more": true, "most": true,
	"must": true, "no": true, "nor": true, "not": true, "now": true, "off": true, "on": true,
	"once": true, "only": true, "onto": true, "or": true, "other": true, "our": true,
	"ours": true, "out": true, "over": true, "own": true, "per": true, "same": true,
	"shall": true, "she": true, "should": true, "so": true, "some": true, "such": true,
	"than": true, "that": true, "the": true, "their": true, "theirs": true, "them": true,
	"then": true, "there": true, "these": true, "they": true, "this": true, "those": true,
	"through": true, "too": true, "under": true, "until": true, "up": true, "use": true,
	"used": true, "using": true, "very": true, "via": true, "was": true, "we": true,
	"were": true, "what": true, "when": true, "where": true, "which": true, "while": true,
	"who": true, "whom": true, "why": true, "will": true, "with": true, "within": true,
	"without": true, "would": true, "you": true, "your": true, "yours": true,
}

func skillErrorf(dir, format string, args ...any) *RuntimeError {
	return runtimeErrorf(ErrSkillInvalid, "skill %q: %s", dir, fmt.Sprintf(format, args...))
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

// parseSkillFile validates one SKILL.md against §6: <= 64 KiB, frontmatter
// with name (matching directory, Agent Skills pattern, <= 64 chars) and
// description (1..1024 characters). allowed-tools is intentionally ignored:
// it never grants tool permissions. The factory validator warns about it and
// about malformed optional fields (W0531, W0532).
func parseSkillFile(content, dir, scope string) (Skill, error) {
	if len(content) > MaxSkillFileBytes {
		return Skill{}, skillErrorf(dir, "file is %d bytes, above the %d byte limit", len(content), MaxSkillFileBytes)
	}
	fm, body, ok := splitSkillFrontmatter(content)
	if !ok {
		return Skill{}, skillErrorf(dir, "missing or unclosed YAML frontmatter fence '---'")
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
		return Skill{}, skillErrorf(dir, "invalid frontmatter YAML: %v", err)
	}
	name := meta.Name
	if name == "" {
		return Skill{}, skillErrorf(dir, "frontmatter name is required")
	}
	if len(name) > MaxSkillNameBytes {
		return Skill{}, skillErrorf(dir, "name %q exceeds %d characters", name, MaxSkillNameBytes)
	}
	if !skillNameRe.MatchString(name) {
		return Skill{}, skillErrorf(dir, "name %q must match %s", name, skillNameRe.String())
	}
	if name != dir {
		return Skill{}, skillErrorf(dir, "name %q must equal its directory name %q", name, dir)
	}
	desc := strings.TrimSpace(meta.Description)
	if desc == "" {
		return Skill{}, skillErrorf(dir, "frontmatter description is required")
	}
	if utf8.RuneCountInString(meta.Description) > MaxSkillDescriptionRunes {
		return Skill{}, skillErrorf(dir, "description exceeds %d characters", MaxSkillDescriptionRunes)
	}
	sum := sha256.Sum256([]byte(body))
	return Skill{
		Name:        name,
		Scope:       scope,
		SHA256:      hex.EncodeToString(sum[:]),
		Description: desc,
		Body:        body,
	}, nil
}

func isSkillNameByte(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-'
}

// containsSkillName reports whether name appears in text as a standalone word
// (case-insensitive, '-' and '_' count as part of a word so "code-review"
// does not match inside "code-reviewer" or "xcode-review").
func containsSkillName(text, name string) bool {
	if text == "" || name == "" {
		return false
	}
	lt := strings.ToLower(text)
	ln := strings.ToLower(name)
	for start := 0; start+len(ln) <= len(lt); {
		idx := strings.Index(lt[start:], ln)
		if idx < 0 {
			return false
		}
		i := start + idx
		j := i + len(ln)
		beforeOK := true
		if i > 0 {
			r, _ := utf8.DecodeLastRuneInString(lt[:i])
			beforeOK = !isSkillNameByte(r)
		}
		afterOK := true
		if j < len(lt) {
			r, _ := utf8.DecodeRuneInString(lt[j:])
			afterOK = !isSkillNameByte(r)
		}
		if beforeOK && afterOK {
			return true
		}
		start = i + 1
	}
	return false
}

// skillTokens lowercases, splits on non-letter/digit runes, drops tokens
// shorter than 3 characters and drops stopwords.
func skillTokens(s string) map[string]struct{} {
	out := make(map[string]struct{})
	for _, tok := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !(unicode.IsLetter(r) || unicode.IsDigit(r))
	}) {
		if utf8.RuneCountInString(tok) < 3 {
			continue
		}
		if skillStopwords[tok] {
			continue
		}
		out[tok] = struct{}{}
	}
	return out
}

func countTokenOverlap(descTokens, corpusTokens map[string]struct{}) int {
	n := 0
	for tok := range descTokens {
		if _, ok := corpusTokens[tok]; ok {
			n++
		}
	}
	return n
}

type skillCandidate struct {
	skill     Skill
	mentioned bool
	score     int
}

// discoverSkills loads and validates visible SKILL.md files for workerName,
// then deterministically activates at most MaxActivatedSkills bodies (and
// MaxActivatedSkillTokens) in rank order. The catalog (visible) always
// contains every valid visible skill; activated may be empty.
func discoverSkills(snap definition.Snapshot, workerName, stageText, title, body string) (visible, activated []Skill, err error) {
	tree, err := parseSnapshotTree(snap)
	if err != nil {
		return nil, nil, err
	}

	byName := make(map[string]Skill)
	for _, f := range tree.Files {
		parts := strings.Split(f.Path, "/")
		var dir, scope string
		switch {
		case len(parts) == 3 && parts[0] == "skills" && parts[2] == "SKILL.md":
			dir, scope = parts[1], "shared"
		case len(parts) == 5 && (parts[0] == "workers" || parts[0] == "agents") &&
			parts[1] == workerName && parts[2] == "skills" && parts[4] == "SKILL.md":
			dir, scope = parts[3], "worker"
		default:
			continue
		}
		sk, perr := parseSkillFile(f.Content, dir, scope)
		if perr != nil {
			return nil, nil, perr
		}
		if prev, exists := byName[sk.Name]; exists && prev.Scope == "worker" && sk.Scope != "worker" {
			continue // worker-scoped skill wins over shared
		}
		byName[sk.Name] = sk
	}

	visible = make([]Skill, 0, len(byName))
	for _, sk := range byName {
		visible = append(visible, sk)
	}
	sort.Slice(visible, func(i, j int) bool { return visible[i].Name < visible[j].Name })

	corpusTokens := skillTokens(strings.Join([]string{stageText, title, body}, "\n"))
	candidates := make([]skillCandidate, 0, len(visible))
	for _, sk := range visible {
		mentioned := containsSkillName(stageText, sk.Name)
		score := countTokenOverlap(skillTokens(sk.Description), corpusTokens)
		if mentioned || score >= 2 {
			candidates = append(candidates, skillCandidate{skill: sk, mentioned: mentioned, score: score})
		}
	}
	// Rank by description-token overlap count first (F17 §6), then an
	// explicitly named skill ahead of a token-only match, then name for a
	// total deterministic order.
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].mentioned != candidates[j].mentioned {
			return candidates[i].mentioned
		}
		return candidates[i].skill.Name < candidates[j].skill.Name
	})

	activated = make([]Skill, 0, MaxActivatedSkills)
	block := ""
	for _, c := range candidates {
		if len(activated) >= MaxActivatedSkills {
			break
		}
		piece := formatActivatedSkill(c.skill)
		candidateBlock := piece
		if block != "" {
			candidateBlock = block + "\n\n" + piece
		}
		if EstimateTokens(candidateBlock) > MaxActivatedSkillTokens {
			continue
		}
		block = candidateBlock
		activated = append(activated, c.skill)
	}
	return visible, activated, nil
}
