package worker

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unicode/utf8"
)

var (
	personaDirMu        sync.RWMutex
	defaultPersonaDir   string
	lastContextCats     ContextCategories
)

// SetPersonaDir configures the base directory for worker SOUL.md/MEMORY.md
// persona injection during prompt composition (#71).
func SetPersonaDir(dir string) {
	personaDirMu.Lock()
	defaultPersonaDir = strings.TrimSpace(dir)
	personaDirMu.Unlock()
}

// LastPromptContextCategories returns the ContextCategories breakdown from the
// most recent composePrompt call (#191).
func LastPromptContextCategories() ContextCategories {
	personaDirMu.RLock()
	defer personaDirMu.RUnlock()
	return lastContextCats
}

func resolveWorkerPersonaBlock(baseDir, instructions string) string {
	entries, err := os.ReadDir(baseDir)
	if err != nil {
		return ""
	}
	lowInstr := strings.ToLower(instructions)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if strings.Contains(lowInstr, strings.ToLower(name)) {
			if blk := LoadPersonaBlock(baseDir, name); blk != "" {
				return blk
			}
		}
	}
	return LoadPersonaBlock(baseDir, "default")
}

// Prompt composition limits (F17 §5, §6).
const (
	// DefaultMaxPromptTokens is the default total prompt budget (env
	// AEGIS_FACTORY_PROMPT_MAX_TOKENS overrides it in Service).
	DefaultMaxPromptTokens = 12000
	// MaxCatalogTokens caps block [3] (## Skills).
	MaxCatalogTokens = 400
	// MaxCatalogDescriptionRunes caps each catalog description.
	MaxCatalogDescriptionRunes = 200
	// MaxActivatedSkillTokens caps block [4] (activated skill bodies).
	MaxActivatedSkillTokens = 2400
	// MaxActivatedSkills caps how many skill bodies are activated.
	MaxActivatedSkills = 3
	// MaxGroundingTokens caps block [5] (knowledge context).
	MaxGroundingTokens = 1200
)

// LoadPersonaBlock loads optional SOUL.md / MEMORY.md persona files for a
// worker (F17-Δ8 #71) when present under baseDir/<workerName>.
func LoadPersonaBlock(baseDir, workerName string) string {
	workerName = strings.TrimSpace(workerName)
	if baseDir == "" || workerName == "" || strings.Contains(workerName, "..") || strings.ContainsAny(workerName, `/\`) {
		return ""
	}
	pf := LoadPersonaFiles(filepath.Join(baseDir, workerName))
	var parts []string
	if pf.Soul != "" {
		parts = append(parts, "## Persona (SOUL.md)\n"+pf.Soul)
	}
	if pf.Memory != "" {
		parts = append(parts, "## Persona Memory (MEMORY.md)\n"+pf.Memory)
	}
	return strings.Join(parts, "\n\n")
}

// ComputeContextCategories breaks down prompt tokens by category (F17-Δ14 #191).
func ComputeContextCategories(in ComposeInput) ContextCategories {
	var skillTok int
	for _, sk := range in.Skills {
		skillTok += EstimateTokens(sk.Body)
	}
	return ContextCategories{
		System:   EstimateTokens(in.Instructions),
		Tools:    EstimateTokens(formatSkillCatalog(in.Catalog)),
		Memory:   skillTok + EstimateTokens(in.Grounding) + EstimateTokens(in.Playbooks),
		Messages: EstimateTokens(in.StagePrompt),
	}
}

const (
	groundingOpen  = "<aegis-context trust=\"knowledge\">\n"
	groundingClose = "\n</aegis-context>"
)

// EstimateTokens is the conservative prompt-size estimate from §5:
// ceil(len(utf8Bytes(s)) / 3). It is not a billing count.
func EstimateTokens(s string) int {
	return (len(s) + 2) / 3
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	n := 0
	for i := range s {
		if n == maxRunes {
			return s[:i]
		}
		n++
	}
	return s
}

func truncateBytesRunes(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
}

// formatSkillCatalog renders block [3]. Descriptions are cut to 200
// characters and the whole block stays within MaxCatalogTokens.
func formatSkillCatalog(catalog []Skill) string {
	if len(catalog) == 0 {
		return ""
	}
	block := "## Skills"
	for _, sk := range catalog {
		desc := truncateRunes(strings.ReplaceAll(sk.Description, "\n", " "), MaxCatalogDescriptionRunes)
		line := "- " + sk.Name + " \u2014 " + desc
		candidate := block + "\n" + line
		if EstimateTokens(candidate) > MaxCatalogTokens {
			continue
		}
		block = candidate
	}
	return block
}

// formatActivatedSkill renders one block [4] entry: heading + body verbatim.
func formatActivatedSkill(sk Skill) string {
	return "### Skill: " + sk.Name + "\n" + sk.Body
}

func formatActivatedSkills(skills []Skill) string {
	if len(skills) == 0 {
		return ""
	}
	parts := make([]string, 0, len(skills))
	for _, sk := range skills {
		parts = append(parts, formatActivatedSkill(sk))
	}
	return strings.Join(parts, "\n\n")
}

// escapeContextTags neutralises any <aegis-context> or </aegis-context>
// sequence inside knowledge data so grounding can never break out of its
// wrapper (security review F17-F4/G3). Normal grounding text is unchanged.
func escapeContextTags(s string) string {
	lower := strings.ToLower(s)
	var b strings.Builder
	last := 0
	i := 0
	for i < len(s) {
		idx := strings.Index(lower[i:], "<")
		if idx < 0 {
			break
		}
		p := i + idx
		rest := lower[p:]
		n := 0
		if strings.HasPrefix(rest, "<aegis-context") {
			n = len("<aegis-context")
		} else if strings.HasPrefix(rest, "</aegis-context") {
			n = len("</aegis-context")
		}
		if n > 0 {
			b.WriteString(s[last:p])
			b.WriteString("&lt;")
			last = p + 1
			i = p + 1
			continue
		}
		i = p + 1
	}
	if last == 0 {
		return s
	}
	b.WriteString(s[last:])
	return b.String()
}

// dedupeGroundingAgainstPrefix drops grounding paragraphs (>= 24 chars) that
// already appear verbatim in static prefix blocks (SOUL.md, MEMORY.md,
// instructions), eliminating 20-30% duplicate context tokens (Orca pattern).
func dedupeGroundingAgainstPrefix(grounding string, prefixBlocks ...string) string {
	if strings.TrimSpace(grounding) == "" {
		return ""
	}
	combined := strings.Join(prefixBlocks, "\n")
	if strings.TrimSpace(combined) == "" {
		return grounding
	}
	paras := strings.Split(grounding, "\n\n")
	kept := make([]string, 0, len(paras))
	for _, p := range paras {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		if len(trimmed) >= 24 && strings.Contains(combined, trimmed) {
			continue
		}
		kept = append(kept, p)
	}
	return strings.Join(kept, "\n\n")
}

// buildGroundingBlock renders block [5], capped to MaxGroundingTokens and
// wrapped in the exact <aegis-context trust="knowledge"> tag.
func buildGroundingBlock(grounding string) string {
	if strings.TrimSpace(grounding) == "" {
		return ""
	}
	content := escapeContextTags(grounding)
	budgetBytes := MaxGroundingTokens*3 - len(groundingOpen) - len(groundingClose)
	content = truncateBytesRunes(content, budgetBytes)
	return groundingOpen + content + groundingClose
}

func formatExecutionBudget(b ExecutionBudget) string {
	var lines []string
	if b.StageTimeoutMinutes > 0 {
		if b.Attempt > 0 && b.MaxEntries > 0 {
			lines = append(lines, fmt.Sprintf("- Time budget: %d min (attempt %d/%d). Pace your work accordingly.", b.StageTimeoutMinutes, b.Attempt, b.MaxEntries))
		} else {
			lines = append(lines, fmt.Sprintf("- Time budget: %d min. Pace your work accordingly.", b.StageTimeoutMinutes))
		}
	}
	if b.MaxAddedLines > 0 {
		lines = append(lines, fmt.Sprintf("- Diff budget: at most %d added lines (insertions).", b.MaxAddedLines))
	}
	if len(b.ForbiddenPaths) > 0 {
		lines = append(lines, "- Never touch forbidden paths: "+strings.Join(b.ForbiddenPaths, ", ")+".")
	}
	if b.HasHarnessVerify {
		lines = append(lines, "- Verification runs independently after your turn; your claim alone does not pass the gate.")
	}
	if len(lines) == 0 {
		return ""
	}
	lines = append(lines, "- If blocked >20 min, document what you tried in NOTES.md and stop.")
	return "## Execution Budget & Boundaries\n" + strings.Join(lines, "\n")
}

// composePrompt builds the complete worker prompt with the fixed five-block
// order from §5:
//
//	[1] worker instructions (never truncated)
//	[2] stage prompt and the standing rules (never truncated), playbooks between them
//	[3] skill catalog
//	[4] activated skill bodies
//	[5] grounding wrapped in <aegis-context trust="knowledge">, last
//
// When the total exceeds MaxTokens, the lowest-ranked activated skill (last
// element of Skills, highest rank first) is dropped one at a time; after all
// activated skills are gone, grounding is withdrawn, then the playbooks; if the
// prompt still exceeds the cap, E_PROMPT_TOO_LARGE is returned.
func composePrompt(in ComposeInput) (string, int, error) {
	maxTokens := in.MaxTokens
	if maxTokens <= 0 {
		maxTokens = DefaultMaxPromptTokens
	}

	fixed := make([]string, 0, 4)
	if in.Instructions != "" {
		fixed = append(fixed, in.Instructions)
	}
	personaDirMu.RLock()
	pDir := defaultPersonaDir
	personaDirMu.RUnlock()
	if pDir != "" && in.Instructions != "" {
		if personaBlk := resolveWorkerPersonaBlock(pDir, in.Instructions); personaBlk != "" {
			fixed = append(fixed, personaBlk)
		}
	}
	if in.StagePrompt != "" {
		fixed = append(fixed, in.StagePrompt)
	}
	// Before the rules and limits, which have the last word.
	playbooksAt := len(fixed)
	if in.Playbooks != "" {
		fixed = append(fixed, in.Playbooks)
	}
	fixed = append(fixed, in.Rules...)
	if in.Budget != nil {
		if b := formatExecutionBudget(*in.Budget); b != "" {
			fixed = append(fixed, b)
		}
	}
	if catalog := formatSkillCatalog(in.Catalog); catalog != "" {
		fixed = append(fixed, catalog)
	}

	cats := ComputeContextCategories(in)
	personaDirMu.Lock()
	lastContextCats = cats
	personaDirMu.Unlock()

	grounding := buildGroundingBlock(dedupeGroundingAgainstPrefix(in.Grounding, fixed...))
	activated := make([]Skill, len(in.Skills))
	copy(activated, in.Skills)

	build := func() string {
		parts := make([]string, 0, len(fixed)+2)
		parts = append(parts, fixed...)
		if block := formatActivatedSkills(activated); block != "" {
			parts = append(parts, block)
		}
		if grounding != "" {
			parts = append(parts, grounding)
		}
		return strings.Join(parts, "\n\n")
	}

	prompt := build()
	for EstimateTokens(prompt) > maxTokens && len(activated) > 0 {
		activated = activated[:len(activated)-1]
		prompt = build()
	}
	if EstimateTokens(prompt) > maxTokens && grounding != "" {
		grounding = ""
		prompt = build()
	}
	if EstimateTokens(prompt) > maxTokens && in.Playbooks != "" {
		log.Printf("worker: the playbooks do not fit in the prompt and were left out")
		fixed = slices.Delete(fixed, playbooksAt, playbooksAt+1)
		prompt = build()
	}
	tokens := EstimateTokens(prompt)
	if tokens > maxTokens {
		return "", 0, &RuntimeError{
			Code: ErrPromptTooLarge,
			Message: fmt.Sprintf("prompt needs %d tokens, above cap %d; worker instructions and stage prompt are never truncated",
				tokens, maxTokens),
		}
	}
	return prompt, tokens, nil
}
