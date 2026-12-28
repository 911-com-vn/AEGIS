package github

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Failure is a check that failed, with the part of its log that says why.
type Failure struct {
	Name string
	URL  string
	Log  string
}

var (
	logTime = regexp.MustCompile(`(?m)^\x{FEFF}?\d{4}-\d{2}-\d{2}T[\d:.]+Z ?`)
	logANSI = regexp.MustCompile(`\x1b\[[0-9;]*[A-Za-z]`)
	logFail = regexp.MustCompile(`--- FAIL|^not ok |^FAIL\b|_test\.go:\d+:|^\s*(error|Error|ERROR|panic|fatal)\b|\berror TS\d+|: undefined|##\[error\]|✗|AssertionError`)
	// Not the fault of the code: nothing ran.
	notStarted = regexp.MustCompile(`(?i)was not started|payments have failed|spending limit|lost communication with the server|no runner`)
)

// ErrorLines keeps the lines of a log that report a failure, with a little
// around each. Without any it returns the end of the log.
func ErrorLines(log string, limit int) string {
	lines := strings.Split(logANSI.ReplaceAllString(logTime.ReplaceAllString(strings.ReplaceAll(log, "\r", ""), ""), ""), "\n")
	keep := make([]bool, len(lines))
	found := false
	for i, l := range lines {
		if logFail.MatchString(l) {
			found = true
			for j := max(0, i-1); j < min(len(lines), i+4); j++ {
				keep[j] = true
			}
		}
	}
	var b strings.Builder
	for i, l := range lines {
		if keep[i] || (!found && i >= len(lines)-60) {
			if len(l) > 400 {
				l = strings.ToValidUTF8(l[:400], "") + "…"
			}
			b.WriteString(l + "\n")
		}
	}
	s := b.String()
	if len(s) > limit {
		s = strings.ToValidUTF8(s[:limit], "") + "\n(cut)"
	}
	return s
}

// CheckCI sums up the checks of a commit: "pending", "success", "failure", or
// "blocked" when checks failed only because they could not start.
func (c *Client) CheckCI(ctx context.Context, repo, sha string) (string, []Failure, error) {
	runs, err := c.CheckRuns(ctx, repo, sha)
	if err != nil {
		return "", nil, err
	}
	if len(runs) == 0 {
		return "pending", nil, nil
	}
	var failed []CheckRun
	for _, r := range runs {
		if r.Status != "completed" {
			return "pending", nil, nil
		}
		if r.Failed() {
			failed = append(failed, r)
		}
	}
	if len(failed) == 0 {
		return "success", nil, nil
	}
	var out []Failure
	for _, r := range failed {
		notes, err := c.Annotations(ctx, repo, r.ID)
		if err != nil {
			return "", nil, err
		}
		if notStarted.MatchString(strings.Join(notes, "\n")) {
			continue
		}
		f := Failure{Name: r.Name, URL: fmt.Sprintf("https://github.com/%s/runs/%d", repo, r.ID)}
		if r.App.Slug == "github-actions" {
			if log, err := c.JobLog(ctx, repo, r.ID); err == nil {
				f.Log = ErrorLines(log, 2500)
			}
		}
		if f.Log == "" {
			f.Log = strings.Join(notes, "\n")
		}
		out = append(out, f)
	}
	if len(out) == 0 {
		return "blocked", nil, nil
	}
	return "failure", out, nil
}

// ClosedBy returns who closed an issue or pull request.
func (c *Client) ClosedBy(ctx context.Context, repo string, number int) (string, error) {
	var out struct {
		ClosedBy *Actor `json:"closed_by"`
	}
	if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d", repo, number), nil, &out, ""); err != nil || out.ClosedBy == nil {
		return "", err
	}
	return out.ClosedBy.Login, nil
}
