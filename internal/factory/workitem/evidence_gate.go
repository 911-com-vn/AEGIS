package workitem

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"strings"
)

// evidenceOutputKey holds what the node found out about the quotes in a stage's
// findings. Like _verify it only ever comes from the daemon.
const evidenceOutputKey = "_evidence"

const maxEvidenceChecks = 50

var reSHA256 = regexp.MustCompile(`^[0-9a-f]{64}$`)

// SourceEvidence is the node's check of the quotes in the findings of a stage, against
// the commit that the stage started from.
type SourceEvidence struct {
	Commit string `json:"commit,omitempty"`
	// Files are the files named by findings that exist at the commit.
	Files  []string     `json:"files,omitempty"`
	Checks []QuoteCheck `json:"checks,omitempty"`
	// Error is set when the node could not check anything.
	Error string `json:"error,omitempty"`
}

// QuoteCheck is the result for one quote: where it is, or why it does not count.
type QuoteCheck struct {
	ID     string `json:"id"` // QuoteID
	Path   string `json:"path,omitempty"`
	Line   int    `json:"line,omitempty"`
	SHA256 string `json:"sha256,omitempty"` // of the file
	Reason string `json:"reason,omitempty"`
}

// QuoteID names a quote from a file. The node computes the same, so a quote that
// it did not check has no result.
func QuoteID(path, quote string) string {
	sum := sha256.Sum256([]byte(path + "\x00" + quote))
	return hex.EncodeToString(sum[:])
}

// EvidenceOf returns the node's check in the recorded output of a stage run, or
// nil when there was none.
func EvidenceOf(outputJSON map[string]any) *SourceEvidence {
	ev, ok := sanitizeEvidence(outputJSON[evidenceOutputKey])
	if !ok {
		return nil
	}
	return &ev
}

func sanitizeEvidence(raw any) (SourceEvidence, bool) {
	if raw == nil {
		return SourceEvidence{}, false
	}
	b, err := json.Marshal(raw)
	if err != nil {
		return SourceEvidence{}, false
	}
	var in SourceEvidence
	if json.Unmarshal(b, &in) != nil {
		return SourceEvidence{}, false
	}
	if !reFullSHA.MatchString(in.Commit) {
		return SourceEvidence{Error: truncateEvidence(in.Error)}, in.Error != ""
	}
	out := SourceEvidence{Commit: in.Commit, Files: in.Files}
	for _, c := range in.Checks {
		if len(out.Checks) == maxEvidenceChecks {
			break
		}
		if c.Reason != "" {
			c = QuoteCheck{ID: c.ID, Reason: truncateEvidence(c.Reason)}
		} else if c.Path == "" || c.Line < 1 || !reSHA256.MatchString(c.SHA256) {
			continue
		}
		out.Checks = append(out.Checks, c)
	}
	return out, true
}

func truncateEvidence(s string) string {
	if len(s) > 300 {
		s = s[:300]
	}
	return strings.ToValidUTF8(s, "")
}

// onlyTrusted reports whether a run's output holds nothing but what the daemon
// vouches for, so that the agent's own part has to come from its text.
func onlyTrusted(outputJSON map[string]any) bool {
	if outputJSON == nil {
		return true
	}
	for k := range outputJSON {
		if k != verifyOutputKey && k != evidenceOutputKey {
			return false
		}
	}
	return len(outputJSON) > 0
}

// RecordFindings writes to the timeline of a scan what became of its findings.
func (s *Service) RecordFindings(ctx context.Context, workItemID, stageRunID string, payload map[string]any) error {
	return s.withWorkItemTx(ctx, func(ctx context.Context) error {
		if _, err := s.cfg.Store.Lock(ctx, workItemID); err != nil {
			return err
		}
		_, err := s.svcAppendEvent(ctx, workItemID, "work_item.findings", "system", "system:intake", stageRunID, "", "", payload)
		return err
	})
}
