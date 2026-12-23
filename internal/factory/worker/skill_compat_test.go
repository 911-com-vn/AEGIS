package worker

import "testing"

func TestCheckSkillCompatibility(t *testing.T) {
	// Claude reads .claude/skills, NOT .agents/skills.
	if w := CheckSkillCompatibility(EngineClaude, ".claude/skills/review/SKILL.md"); w != nil {
		t.Fatalf("expected compatible, got %+v", w)
	}
	if w := CheckSkillCompatibility(EngineClaude, ".agents/skills/review/SKILL.md"); w == nil {
		t.Fatal("expected warning for .agents/skills under claude")
	}

	// Shared factory skills/ dir works across all engines.
	for _, eng := range []string{EngineClaude, EngineCodex, EngineAgy, "opencode"} {
		if w := CheckSkillCompatibility(eng, "skills/lint/SKILL.md"); w != nil {
			t.Fatalf("engine %s should accept shared skills/: %+v", eng, w)
		}
	}

	// OpenCode reads .claude/skills, .agents/skills, and .opencode/skills.
	for _, p := range []string{".claude/skills/a", ".agents/skills/b", ".opencode/skills/c"} {
		if w := CheckSkillCompatibility("opencode", p); w != nil {
			t.Fatalf("opencode should read %s: %+v", p, w)
		}
	}

	// Codex reads .agents/skills, NOT .gemini/skills.
	if w := CheckSkillCompatibility(EngineCodex, ".gemini/skills/foo"); w == nil {
		t.Fatal("expected warning for .gemini/skills under codex")
	}
}
