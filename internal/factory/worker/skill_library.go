package worker

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// F17-Δ5 #10: Immutable Local Skill Library & Revision Pinning
// (mirrors OpenBot local-skill-library.ts).
// Revisions are stored immutably under <baseDir>/local-skills/<uuid>/<rev>/bundle.zip.

var (
	ErrLocalModification = errors.New("installed skill has local modifications; refusing overwrite")
	ErrInvalidSkillID    = errors.New("invalid skill_id")
)

func validateLocalSkillID(skillID string) error {
	if skillID == "" || len(skillID) > 128 || strings.HasPrefix(skillID, ".") ||
		strings.Contains(skillID, "..") || strings.ContainsAny(skillID, `/\`) {
		return fmt.Errorf("%w: must be a safe identifier", ErrInvalidSkillID)
	}
	for _, r := range skillID {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' || r == '.') {
			return fmt.Errorf("%w: unsupported character %q", ErrInvalidSkillID, r)
		}
	}
	return nil
}

type SkillRevision struct {
	SkillID  string `json:"skill_id"`
	Revision int    `json:"revision"`
	SHA256   string `json:"sha256"`
	Path     string `json:"path"`
}

type InstalledSkill struct {
	AgentID     string `json:"agent_id"`
	SkillID     string `json:"skill_id"`
	Revision    int    `json:"revision"`
	SHA256      string `json:"sha256"`
	LocalSHA256 string `json:"local_sha256"`
}

type LocalSkillLibrary struct {
	mu        sync.RWMutex
	baseDir   string
	revisions map[string][]SkillRevision
	installed map[string]InstalledSkill // key: agentID + ":" + skillID
}

func NewLocalSkillLibrary(baseDir string) *LocalSkillLibrary {
	return &LocalSkillLibrary{
		baseDir:   baseDir,
		revisions: map[string][]SkillRevision{},
		installed: map[string]InstalledSkill{},
	}
}

func (l *LocalSkillLibrary) Publish(skillID string, bundle []byte) (SkillRevision, error) {
	if err := validateLocalSkillID(skillID); err != nil {
		return SkillRevision{}, err
	}
	sum := sha256.Sum256(bundle)
	digest := hex.EncodeToString(sum[:])

	l.mu.Lock()
	defer l.mu.Unlock()
	rev := len(l.revisions[skillID]) + 1
	root := filepath.Clean(filepath.Join(l.baseDir, "local-skills"))
	p := filepath.Join(root, skillID, fmt.Sprintf("%d", rev), "bundle.zip")
	rel, err := filepath.Rel(root, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return SkillRevision{}, fmt.Errorf("%w: path escapes skill root", ErrInvalidSkillID)
	}
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return SkillRevision{}, err
	}
	if err := os.WriteFile(p, bundle, 0o400); err != nil {
		return SkillRevision{}, err
	}
	rec := SkillRevision{SkillID: skillID, Revision: rev, SHA256: digest, Path: p}
	l.revisions[skillID] = append(l.revisions[skillID], rec)
	return rec, nil
}

func (l *LocalSkillLibrary) Latest(skillID string) (SkillRevision, bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	revs := l.revisions[skillID]
	if len(revs) == 0 {
		return SkillRevision{}, false
	}
	return revs[len(revs)-1], true
}

func (l *LocalSkillLibrary) Install(agentID, skillID string, revision int, currentLocalSHA string) (InstalledSkill, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	revs := l.revisions[skillID]
	if revision < 1 || revision > len(revs) {
		return InstalledSkill{}, fmt.Errorf("skill %q revision %d not found", skillID, revision)
	}
	key := agentID + ":" + skillID
	if prev, ok := l.installed[key]; ok && currentLocalSHA != "" && currentLocalSHA != prev.SHA256 {
		return InstalledSkill{}, ErrLocalModification
	}
	target := revs[revision-1]
	inst := InstalledSkill{
		AgentID:     agentID,
		SkillID:     skillID,
		Revision:    target.Revision,
		SHA256:      target.SHA256,
		LocalSHA256: target.SHA256,
	}
	l.installed[key] = inst
	return inst, nil
}

// HydrateRevision loads a persisted skill revision record into memory (e.g. from Postgres 0024).
func (l *LocalSkillLibrary) HydrateRevision(rev SkillRevision) {
	if rev.SkillID == "" || rev.Revision < 1 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	list := l.revisions[rev.SkillID]
	for _, existing := range list {
		if existing.Revision == rev.Revision {
			return
		}
	}
	l.revisions[rev.SkillID] = append(list, rev)
}

// HydrateInstall loads a persisted skill install record into memory (e.g. from Postgres 0024).
func (l *LocalSkillLibrary) HydrateInstall(inst InstalledSkill) {
	if inst.AgentID == "" || inst.SkillID == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.installed[inst.AgentID+":"+inst.SkillID] = inst
}

// UpdateAvailable reports whether a newer revision exists than pinned by agentID.
func (l *LocalSkillLibrary) UpdateAvailable(agentID, skillID string) (latest int, hasUpdate bool) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	revs := l.revisions[skillID]
	inst, ok := l.installed[agentID+":"+skillID]
	if !ok || len(revs) == 0 {
		return 0, false
	}
	top := revs[len(revs)-1].Revision
	return top, top > inst.Revision
}
