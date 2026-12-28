package worker

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

var (
	ErrStudioSkillRevisionNotFound = errors.New("skill_revision_not_found")
	ErrEvalInputNotFound     = errors.New("skill_eval_input_not_found")
)

type StudioSkillRevision struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	SkillName   string    `json:"skill_name"`
	Version     int       `json:"version"`
	Content     string    `json:"content"`
	Checksum    string    `json:"checksum"`
	ChangeNote  string    `json:"change_note,omitempty"`
	CreatedBy   string    `json:"created_by"`
	CreatedAt   time.Time `json:"created_at"`
}

type SkillEvalInput struct {
	ID                 string     `json:"id"`
	WorkspaceID        string     `json:"workspace_id"`
	SkillName          string     `json:"skill_name"`
	Title              string     `json:"title"`
	InputPrompt        string     `json:"input_prompt"`
	ExpectedAssertions []string   `json:"expected_assertions"`
	LastRunStatus      string     `json:"last_run_status,omitempty"`
	LastRunOutput      string     `json:"last_run_output,omitempty"`
	LastRunAt          *time.Time `json:"last_run_at,omitempty"`
	CreatedBy          string     `json:"created_by"`
	CreatedAt          time.Time  `json:"created_at"`
}

type WorkerInstructionRevision struct {
	ID            string    `json:"id"`
	FactoryID     string    `json:"factory_id"`
	WorkerName    string    `json:"worker_name"`
	SnapshotID    string    `json:"snapshot_id"`
	ContentSHA256 string    `json:"content_sha256"`
	DiffSummary   string    `json:"diff_summary,omitempty"`
	CreatedBy     string    `json:"created_by"`
	CreatedAt     time.Time `json:"created_at"`
}

type SkillStudioStore struct {
	mu           sync.RWMutex
	revisions    map[string][]StudioSkillRevision             // ws|skill -> ordered versions
	evalInputs   map[string]SkillEvalInput              // id -> eval input
	instructions map[string][]WorkerInstructionRevision // factory|worker -> ordered revisions
}

func NewSkillStudioStore() *SkillStudioStore {
	return &SkillStudioStore{
		revisions:    map[string][]StudioSkillRevision{},
		evalInputs:   map[string]SkillEvalInput{},
		instructions: map[string][]WorkerInstructionRevision{},
	}
}

func newStudioID(prefix string) string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return prefix + "_" + hex.EncodeToString(b[:])
}

func sha256String(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

func (s *SkillStudioStore) SaveRevision(ws, skill, content, note, actor string) StudioSkillRevision {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ws + "|" + skill
	list := s.revisions[key]
	rev := StudioSkillRevision{
		ID:          newStudioID("skrev"),
		WorkspaceID: ws,
		SkillName:   skill,
		Version:     len(list) + 1,
		Content:     content,
		Checksum:    sha256String(content),
		ChangeNote:  strings.TrimSpace(note),
		CreatedBy:   actor,
		CreatedAt:   time.Now().UTC(),
	}
	s.revisions[key] = append(list, rev)
	return rev
}

func (s *SkillStudioStore) ListRevisions(ws, skill string) []StudioSkillRevision {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.revisions[ws+"|"+skill]
	out := make([]StudioSkillRevision, len(src))
	copy(out, src)
	return out
}

// RestoreRevision restores an older version by creating a new revision N+1 (#10).
func (s *SkillStudioStore) RestoreRevision(ws, skill string, version int, actor string) (StudioSkillRevision, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := ws + "|" + skill
	list := s.revisions[key]
	var target *StudioSkillRevision
	for i := range list {
		if list[i].Version == version {
			target = &list[i]
			break
		}
	}
	if target == nil {
		return StudioSkillRevision{}, ErrStudioSkillRevisionNotFound
	}
	restored := StudioSkillRevision{
		ID:          newStudioID("skrev"),
		WorkspaceID: ws,
		SkillName:   skill,
		Version:     len(list) + 1,
		Content:     target.Content,
		Checksum:    target.Checksum,
		ChangeNote:  fmt.Sprintf("Restored from v%d", version),
		CreatedBy:   actor,
		CreatedAt:   time.Now().UTC(),
	}
	s.revisions[key] = append(list, restored)
	return restored, nil
}

func (s *SkillStudioStore) SaveEvalInput(in SkillEvalInput) SkillEvalInput {
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.ID == "" {
		in.ID = newStudioID("skeval")
	}
	if in.CreatedAt.IsZero() {
		in.CreatedAt = time.Now().UTC()
	}
	s.evalInputs[in.ID] = in
	return in
}

func (s *SkillStudioStore) ListEvalInputs(ws, skill string) []SkillEvalInput {
	s.mu.RLock()
	defer s.mu.RUnlock()
	out := make([]SkillEvalInput, 0)
	for _, ev := range s.evalInputs {
		if (ws == "" || ev.WorkspaceID == ws) && (skill == "" || ev.SkillName == skill) {
			out = append(out, ev)
		}
	}
	return out
}

func (s *SkillStudioStore) GetEvalInput(id string) (SkillEvalInput, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	ev, ok := s.evalInputs[id]
	return ev, ok
}

// RunEvalInput evaluates candidateOutput against all expected_assertions (#11).
func (s *SkillStudioStore) RunEvalInput(id, candidateOutput string) (SkillEvalInput, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ev, ok := s.evalInputs[id]
	if !ok {
		return SkillEvalInput{}, false, ErrEvalInputNotFound
	}
	passed := true
	for _, assertion := range ev.ExpectedAssertions {
		if strings.TrimSpace(assertion) != "" && !strings.Contains(candidateOutput, assertion) {
			passed = false
			break
		}
	}
	now := time.Now().UTC()
	ev.LastRunAt = &now
	ev.LastRunOutput = candidateOutput
	if passed {
		ev.LastRunStatus = "pass"
	} else {
		ev.LastRunStatus = "fail"
	}
	s.evalInputs[id] = ev
	return ev, passed, nil
}

func (s *SkillStudioStore) RecordInstructionRevision(factoryID, workerName, snapshotID, content, diffSummary, actor string) WorkerInstructionRevision {
	s.mu.Lock()
	defer s.mu.Unlock()
	key := factoryID + "|" + workerName
	rev := WorkerInstructionRevision{
		ID:            newStudioID("wirev"),
		FactoryID:     factoryID,
		WorkerName:    workerName,
		SnapshotID:    snapshotID,
		ContentSHA256: sha256String(content),
		DiffSummary:   diffSummary,
		CreatedBy:     actor,
		CreatedAt:     time.Now().UTC(),
	}
	s.instructions[key] = append(s.instructions[key], rev)
	return rev
}

func (s *SkillStudioStore) ListInstructionRevisions(factoryID, workerName string) []WorkerInstructionRevision {
	s.mu.RLock()
	defer s.mu.RUnlock()
	src := s.instructions[factoryID+"|"+workerName]
	out := make([]WorkerInstructionRevision, len(src))
	copy(out, src)
	return out
}
