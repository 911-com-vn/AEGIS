package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const highRiskLineLimit = 400

var (
	lowRiskExtensions = []string{
		".md", ".txt", ".css", ".scss", ".svg", ".png", ".jpg", ".jpeg", ".webp",
	}
	sensitivePathPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(^|/)auth(/|$|\.)`),
		regexp.MustCompile(`(?i)(^|/)pay(ment|ments)?(/|$|\.)`),
		regexp.MustCompile(`(?i)(^|/)billing(/|$|\.)`),
		regexp.MustCompile(`(?i)(^|/)db/migrations/`),
		regexp.MustCompile(`(?i)(^|/)migrations/`),
		regexp.MustCompile(`(?i)secret`),
		regexp.MustCompile(`(?i)(^|/)\.github/`),
		regexp.MustCompile(`(?i)(^|/)factory/risk\.py$`),
		regexp.MustCompile(`(?i)(^|/)cmd/aegis-verify/`),
		regexp.MustCompile(`(?i)(^|/)policy_gate\.go$`),
		regexp.MustCompile(`(?i)(^|/)decision_auth\.go$`),
		regexp.MustCompile(`(?i)(^|/)principal_tokens\.go$`),
		regexp.MustCompile(`(?i)(^|/)vault_broker\.go$`),
	}
	testPathPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)(^|/)tests?/`),
		regexp.MustCompile(`(?i)(^|/)test-fixtures/`),
		regexp.MustCompile(`(?i)_test\.go$`),
		regexp.MustCompile(`(?i)\.(test|spec)\.[cm]?[jt]sx?$`),
		regexp.MustCompile(`(?i)_test\.py$`),
	}
	safeGitRefRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/@~^-]{0,127}$`)
)

type numstatEntry struct {
	Path    string
	Added   int
	Deleted int
}

type riskReport struct {
	RiskLevel        string   `json:"risk_level"`
	TotalLines       int      `json:"total_lines"`
	AddedLines       int      `json:"added_lines"`
	DeletedLines     int      `json:"deleted_lines"`
	DeletedTestLines int      `json:"deleted_test_lines"`
	FileCount        int      `json:"file_count"`
	Reasons          []string `json:"reasons"`
}

func isTestPath(p string) bool {
	norm := strings.ReplaceAll(p, "\\", "/")
	for _, re := range testPathPatterns {
		if re.MatchString(norm) {
			return true
		}
	}
	return false
}

func isSensitivePath(p string) bool {
	norm := strings.ReplaceAll(p, "\\", "/")
	for _, re := range sensitivePathPatterns {
		if re.MatchString(norm) {
			return true
		}
	}
	return false
}

func isLowRiskPath(p string) bool {
	norm := strings.ToLower(strings.ReplaceAll(p, "\\", "/"))
	if isSensitivePath(norm) {
		return false
	}
	for _, ext := range lowRiskExtensions {
		if strings.HasSuffix(norm, ext) {
			return true
		}
	}
	return false
}

func parseNumstat(text string) []numstatEntry {
	var out []numstatEntry
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		if len(parts) < 3 {
			continue
		}
		added := 0
		if parts[0] != "-" {
			if n, err := strconv.Atoi(parts[0]); err == nil {
				added = n
			}
		}
		deleted := 0
		if parts[1] != "-" {
			if n, err := strconv.Atoi(parts[1]); err == nil {
				deleted = n
			}
		}
		out = append(out, numstatEntry{Path: parts[2], Added: added, Deleted: deleted})
	}
	return out
}

func classifyRiskEntries(entries []numstatEntry, maxLines int) riskReport {
	if maxLines <= 0 {
		maxLines = highRiskLineLimit
	}
	added, deleted, deletedTest := 0, 0, 0
	var sensitive []string
	for _, e := range entries {
		added += e.Added
		deleted += e.Deleted
		if isTestPath(e.Path) {
			deletedTest += e.Deleted
		}
		if isSensitivePath(e.Path) {
			sensitive = append(sensitive, e.Path)
		}
	}
	total := added + deleted
	var reasons []string
	if len(sensitive) > 0 {
		sort.Strings(sensitive)
		if len(sensitive) > 5 {
			sensitive = sensitive[:5]
		}
		reasons = append(reasons, "sensitive_paths:"+strings.Join(sensitive, ","))
	}
	if deletedTest > 0 {
		reasons = append(reasons, fmt.Sprintf("tests_lines_deleted:%d", deletedTest))
	}
	if total > maxLines {
		reasons = append(reasons, fmt.Sprintf("diff_exceeds_%d_lines:%d", maxLines, total))
	}

	riskLevel := "medium"
	switch {
	case len(reasons) > 0:
		riskLevel = "high"
	case len(entries) == 0:
		riskLevel = "low"
		reasons = append(reasons, "empty_diff")
	default:
		allLow := true
		for _, e := range entries {
			if !isLowRiskPath(e.Path) {
				allLow = false
				break
			}
		}
		if allLow {
			riskLevel = "low"
			reasons = append(reasons, "docs_or_static_only")
		} else {
			reasons = append(reasons, "standard_code_change")
		}
	}

	return riskReport{
		RiskLevel:        riskLevel,
		TotalLines:       total,
		AddedLines:       added,
		DeletedLines:     deleted,
		DeletedTestLines: deletedTest,
		FileCount:        len(entries),
		Reasons:          reasons,
	}
}

func validateGitRef(ref string) (string, error) {
	val := strings.TrimSpace(ref)
	if val == "" || strings.Contains(val, "..") || !safeGitRefRe.MatchString(val) {
		return "", fmt.Errorf("unsafe_git_ref:%q", val)
	}
	return val, nil
}

func collectGitNumstat(baseRef, headRef string) (string, error) {
	sb, err := validateGitRef(baseRef)
	if err != nil {
		return "", err
	}
	sh, err := validateGitRef(headRef)
	if err != nil {
		return "", err
	}
	out, err := exec.Command("git", "diff", "--numstat", sb+"..."+sh, "--").Output()
	if err != nil {
		out, err = exec.Command("git", "diff", "--numstat", sb, sh, "--").Output()
		if err != nil {
			var ee *exec.ExitError
			if errors.As(err, &ee) && len(ee.Stderr) > 0 {
				return "", errors.New(strings.TrimSpace(string(ee.Stderr)))
			}
			return "", fmt.Errorf("git diff --numstat failed: %w", err)
		}
	}
	return string(out), nil
}

func runRiskCmd(args []string) int {
	fs := flag.NewFlagSet("risk", flag.ContinueOnError)
	baseRef := fs.String("base", "origin/main", "Base git ref")
	headRef := fs.String("head", "HEAD", "Head git ref")
	maxLines := fs.Int("max-lines", highRiskLineLimit, "Maximum total diff lines before high risk")
	if err := fs.Parse(args); err != nil {
		fmt.Fprintf(os.Stderr, "risk flag error: %v\n", err)
		return 2
	}
	numstat, err := collectGitNumstat(*baseRef, *headRef)
	if err != nil {
		fallback := riskReport{RiskLevel: "high", Reasons: []string{"risk_sorter_error:" + err.Error()}}
		_ = json.NewEncoder(os.Stdout).Encode(fallback)
		return 1
	}
	rep := classifyRiskEntries(parseNumstat(numstat), *maxLines)
	enc := json.NewEncoder(os.Stdout)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(rep)
	return 0
}
