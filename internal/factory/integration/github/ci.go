package github

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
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
	// A test runner prints these as failed, but does not count them.
	expected = regexp.MustCompile(`^\s*not ok .*# (?i:todo|skip)\b`)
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
		if logFail.MatchString(l) && !expected.MatchString(l) {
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

// LastGreen returns the newest commit of a branch whose workflow runs all
// passed, among the recent ones.
func (c *Client) LastGreen(ctx context.Context, repo, branch string) (string, error) {
	var out struct {
		Runs []struct {
			HeadSHA    string `json:"head_sha"`
			Conclusion string `json:"conclusion"`
		} `json:"workflow_runs"`
	}
	q := url.Values{"branch": {branch}, "event": {"push"}, "status": {"completed"}, "per_page": {"100"}}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/actions/runs?"+q.Encode(), nil, &out, ""); err != nil {
		return "", err
	}
	red := map[string]bool{}
	for _, r := range out.Runs {
		red[r.HeadSHA] = red[r.HeadSHA] || r.Conclusion != "success"
	}
	for _, r := range out.Runs { // newest first
		if !red[r.HeadSHA] {
			return r.HeadSHA, nil
		}
	}
	return "", nil
}

// Commit is one commit of a comparison.
type Commit struct{ SHA, Message string }

// Compare lists the commits after base up to head, oldest first.
func (c *Client) Compare(ctx context.Context, repo, base, head string) ([]Commit, error) {
	var out struct {
		Commits []struct {
			SHA    string `json:"sha"`
			Commit struct {
				Message string `json:"message"`
			} `json:"commit"`
		} `json:"commits"`
	}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/compare/"+base+"..."+head, nil, &out, ""); err != nil {
		return nil, err
	}
	commits := make([]Commit, 0, len(out.Commits))
	for _, x := range out.Commits {
		commits = append(commits, Commit{SHA: x.SHA, Message: x.Commit.Message})
	}
	return commits, nil
}

// Issue is an open issue.
type Issue struct {
	Number      int             `json:"number"`
	Title       string          `json:"title"`
	Body        string          `json:"body"`
	HTMLURL     string          `json:"html_url"`
	User        Actor           `json:"user"`
	PullRequest json.RawMessage `json:"pull_request"`
}

// IssuesLabelled lists the open issues with a label, oldest first.
func (c *Client) IssuesLabelled(ctx context.Context, repo, label string) ([]Issue, error) {
	q := url.Values{"labels": {label}, "state": {"open"}, "direction": {"asc"}, "per_page": {"50"}}
	var all []Issue
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/issues?"+q.Encode(), nil, &all, ""); err != nil {
		return nil, err
	}
	return slices.DeleteFunc(all, func(i Issue) bool { return len(i.PullRequest) > 0 }), nil
}

// Labelling says who put a label on an issue.
type Labelling struct {
	ID        int64     `json:"id"`
	Event     string    `json:"event"`
	Actor     Actor     `json:"actor"`
	CreatedAt time.Time `json:"created_at"`
	Label     struct {
		Name string `json:"name"`
	} `json:"label"`
}

// LastLabelling returns the newest time a label was put on an issue, or nil.
func (c *Client) LastLabelling(ctx context.Context, repo string, number int, label string) (*Labelling, error) {
	var last *Labelling
	for page := 1; page <= 10; page++ {
		var events []Labelling
		if err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d/events?per_page=100&page=%d", repo, number, page), nil, &events, ""); err != nil {
			return nil, err
		}
		for i := range events {
			if events[i].Event == "labeled" && strings.EqualFold(events[i].Label.Name, label) {
				last = &events[i]
			}
		}
		if len(events) < 100 {
			break
		}
	}
	return last, nil
}

// CommitsSince lists the commits of a branch since a time, newest first.
func (c *Client) CommitsSince(ctx context.Context, repo, branch string, since time.Time) ([]Commit, error) {
	var out []struct {
		SHA    string `json:"sha"`
		Commit struct {
			Message string `json:"message"`
		} `json:"commit"`
	}
	q := url.Values{"sha": {branch}, "since": {since.UTC().Format(time.RFC3339)}, "per_page": {"100"}}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/commits?"+q.Encode(), nil, &out, ""); err != nil {
		return nil, err
	}
	commits := make([]Commit, 0, len(out))
	for _, x := range out {
		commits = append(commits, Commit{SHA: x.SHA, Message: x.Commit.Message})
	}
	return commits, nil
}

// FirstParent returns the commit before another one on its branch.
func (c *Client) FirstParent(ctx context.Context, repo, sha string) (string, error) {
	var out struct {
		Parents []struct{ SHA string } `json:"parents"`
	}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/git/commits/"+sha, nil, &out, ""); err != nil {
		return "", err
	}
	if len(out.Parents) == 0 {
		return "", fmt.Errorf("%w: %s has no parent", ErrNotFound, sha)
	}
	return out.Parents[0].SHA, nil
}
