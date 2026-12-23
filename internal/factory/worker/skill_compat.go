package worker

import (
	"fmt"
	"path/filepath"
	"strings"
)

// SkillCompatibilityWarning flags a skill placed in a folder that the target
// engine CLI does not read (F17-Δ4 #10, adapted from OpenBot
// `docs/architecture/skills-and-plugins.md`).
type SkillCompatibilityWarning struct {
	Engine    string   `json:"engine"`
	SkillPath string   `json:"skill_path"`
	ReadDirs  []string `json:"read_dirs"`
	Message   string   `json:"message"`
}

// SkillDirsForEngine returns the workspace-relative skill directories read by
// each engine CLI.
func SkillDirsForEngine(engine string) []string {
	switch strings.ToLower(strings.TrimSpace(engine)) {
	case EngineClaude:
		return []string{".claude/skills", "skills"}
	case EngineCodex:
		return []string{".agents/skills", "skills"}
	case "opencode":
		return []string{".agents/skills", ".claude/skills", ".opencode/skills", "skills"}
	case EngineAgy:
		return []string{".agents/skills", ".gemini/skills", "skills"}
	default:
		return []string{".agents/skills", "skills"}
	}
}

// CheckSkillCompatibility returns a warning when `skillPath` lives under a
// known engine-specific skill root that `engine` does not read.
func CheckSkillCompatibility(engine, skillPath string) *SkillCompatibilityWarning {
	norm := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(skillPath)), "./")
	if norm == "" {
		return nil
	}
	readDirs := SkillDirsForEngine(engine)
	for _, dir := range readDirs {
		if norm == dir || strings.HasPrefix(norm, dir+"/") {
			return nil
		}
	}
	knownRoots := []string{
		".claude/skills",
		".agents/skills",
		".opencode/skills",
		".gemini/skills",
		".cline/skills",
		".cursor/skills",
	}
	for _, root := range knownRoots {
		if norm == root || strings.HasPrefix(norm, root+"/") {
			return &SkillCompatibilityWarning{
				Engine:    engine,
				SkillPath: norm,
				ReadDirs:  readDirs,
				Message: fmt.Sprintf(
					"skill %q is under %s which engine %q does not read (expected one of: %s)",
					norm, root, engine, strings.Join(readDirs, ", "),
				),
			}
		}
	}
	return nil
}
