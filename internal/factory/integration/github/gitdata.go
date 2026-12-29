package github

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrNotFound is returned for a 404.
var ErrNotFound = errors.New("github: not found")

// call sends a request and decodes the answer into out, if it is not nil.
func (c *Client) call(ctx context.Context, method, path string, body, out any, workItemID string) error {
	raw, status, err := c.do(ctx, method, path, body, workItemID, "")
	if err != nil {
		return err
	}
	if status == http.StatusNotFound {
		return fmt.Errorf("%w: %s", ErrNotFound, path)
	}
	if err := checkStatus(status, raw); err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(raw, out)
}

// CommitTree returns the tree of a commit.
func (c *Client) CommitTree(ctx context.Context, repo, sha string) (string, error) {
	var out struct {
		Tree struct{ SHA string } `json:"tree"`
	}
	err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/git/commits/"+sha, nil, &out, "")
	return out.Tree.SHA, err
}

// CreateBlob stores file content. It is sent as it is: the redaction of other
// calls would change what was verified, so the caller has to check it before.
func (c *Client) CreateBlob(ctx context.Context, repo string, content []byte, workItemID string) (string, error) {
	var out struct{ SHA string }
	err := c.call(withoutRedaction(ctx), http.MethodPost, "/repos/"+repo+"/git/blobs", map[string]any{
		"content": base64.StdEncoding.EncodeToString(content), "encoding": "base64",
	}, &out, workItemID)
	return out.SHA, err
}

// TreeEntry is a file of a new tree. An empty SHA deletes the path.
type TreeEntry struct{ Path, Mode, SHA string }

// CreateTree builds a tree from another one and the files that differ.
func (c *Client) CreateTree(ctx context.Context, repo, baseTree string, entries []TreeEntry, workItemID string) (string, error) {
	tree := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		item := map[string]any{"path": e.Path, "mode": "100644", "type": "blob", "sha": nil}
		if e.SHA != "" {
			item["mode"], item["sha"] = e.Mode, e.SHA
		}
		tree = append(tree, item)
	}
	var out struct{ SHA string }
	err := c.call(withoutRedaction(ctx), http.MethodPost, "/repos/"+repo+"/git/trees", map[string]any{"base_tree": baseTree, "tree": tree}, &out, workItemID)
	return out.SHA, err
}

// CreateCommit creates a commit that no branch points to yet.
func (c *Client) CreateCommit(ctx context.Context, repo, message, tree, parent, workItemID string) (string, error) {
	var out struct{ SHA string }
	err := c.call(ctx, http.MethodPost, "/repos/"+repo+"/git/commits", map[string]any{
		"message": message, "tree": tree, "parents": []string{parent},
	}, &out, workItemID)
	return out.SHA, err
}

// BranchHead returns the commit of a branch, or "" if there is no such branch.
func (c *Client) BranchHead(ctx context.Context, repo, branch string) (string, error) {
	var out struct {
		Object struct{ SHA string } `json:"object"`
	}
	err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/git/ref/heads/"+branch, nil, &out, "")
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	return out.Object.SHA, err
}

// AdvanceBranch moves a branch forward. It never forces.
func (c *Client) AdvanceBranch(ctx context.Context, repo, branch, sha, workItemID string) error {
	return c.call(ctx, http.MethodPatch, "/repos/"+repo+"/git/refs/heads/"+branch, map[string]any{"sha": sha, "force": false}, nil, workItemID)
}

// PullRequest is what the publisher needs to know about one.
type PullRequest struct {
	Number         int    `json:"number"`
	HTMLURL        string `json:"html_url"`
	State          string `json:"state"` // open | closed
	Draft          bool   `json:"draft"`
	Merged         bool   `json:"merged"`
	MergeCommitSHA string `json:"merge_commit_sha"`
	MergedBy       Actor  `json:"merged_by"`
	Head           struct {
		SHA string `json:"sha"`
		Ref string `json:"ref"`
	} `json:"head"`
}

// Actor is a GitHub account.
type Actor struct {
	Login string `json:"login"`
	Type  string `json:"type"`
}

// FindPullRequest returns the newest pull request of a branch, or nil.
func (c *Client) FindPullRequest(ctx context.Context, repo, branch string) (*PullRequest, error) {
	owner, _, _ := strings.Cut(repo, "/")
	q := url.Values{"head": {owner + ":" + branch}, "state": {"all"}, "per_page": {"1"}}
	var out []PullRequest
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/pulls?"+q.Encode(), nil, &out, ""); err != nil || len(out) == 0 {
		return nil, err
	}
	return &out[0], nil
}

// OpenDraft opens a draft pull request.
func (c *Client) OpenDraft(ctx context.Context, repo, title, head, base, body, workItemID string) (*PullRequest, error) {
	var out PullRequest
	err := c.call(ctx, http.MethodPost, "/repos/"+repo+"/pulls", map[string]any{
		"title": title, "head": head, "base": base, "body": body, "draft": true,
	}, &out, workItemID)
	return &out, err
}

// GetPullRequest reads one pull request.
func (c *Client) GetPullRequest(ctx context.Context, repo string, number int) (*PullRequest, error) {
	var out PullRequest
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d", repo, number), nil, &out, "")
	return &out, err
}

// CheckRun is one check on a commit.
type CheckRun struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Status     string `json:"status"`     // queued | in_progress | completed
	Conclusion string `json:"conclusion"` // success | failure | skipped | ...
	App        struct {
		Slug string `json:"slug"`
	} `json:"app"`
}

// Failed reports whether the check says that something is wrong.
func (r CheckRun) Failed() bool {
	return r.Conclusion == "failure" || r.Conclusion == "timed_out" || r.Conclusion == "startup_failure"
}

// CheckRuns returns the newest run of every check on a commit.
func (c *Client) CheckRuns(ctx context.Context, repo, sha string) ([]CheckRun, error) {
	var out struct {
		CheckRuns []CheckRun `json:"check_runs"`
	}
	err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/commits/"+sha+"/check-runs?filter=latest&per_page=100", nil, &out, "")
	return out.CheckRuns, err
}

// Annotations returns what GitHub says about a check, such as why it did not start.
func (c *Client) Annotations(ctx context.Context, repo string, checkID int64) ([]string, error) {
	var out []struct {
		Message string `json:"message"`
	}
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/check-runs/%d/annotations", repo, checkID), nil, &out, "")
	messages := make([]string, 0, len(out))
	for _, a := range out {
		messages = append(messages, a.Message)
	}
	return messages, err
}

const (
	maxLogRead = 64 << 20
	logTail    = 256 << 10
)

// JobLog returns the end of the log of an Actions job.
func (c *Client) JobLog(ctx context.Context, repo string, jobID int64) (string, error) {
	resp, err := c.send(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/actions/jobs/%d/logs", repo, jobID), nil, "", "")
	if err != nil {
		return "", err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("github job log http %d", resp.StatusCode)
	}
	var tail []byte
	buf := make([]byte, 64<<10)
	for r := io.LimitReader(resp.Body, maxLogRead); ; {
		n, err := r.Read(buf)
		tail = append(tail, buf[:n]...)
		if len(tail) > 2*logTail {
			tail = append([]byte(nil), tail[len(tail)-logTail:]...)
		}
		if err != nil {
			if len(tail) > logTail {
				tail = tail[len(tail)-logTail:]
			}
			if errors.Is(err, io.EOF) {
				err = nil
			}
			return strings.ToValidUTF8(string(tail), ""), err
		}
	}
}

// Review is one review of a pull request.
type Review struct {
	ID    int64  `json:"id"`
	User  Actor  `json:"user"`
	State string `json:"state"` // APPROVED | CHANGES_REQUESTED | COMMENTED
	Body  string `json:"body"`
}

// Reviews lists the reviews of a pull request, oldest first.
func (c *Client) Reviews(ctx context.Context, repo string, number int) ([]Review, error) {
	var out []Review
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d/reviews?per_page=100", repo, number), nil, &out, "")
	return out, err
}

// ReviewComment is a comment on a line, which belongs to a review.
type ReviewComment struct {
	ReviewID int64  `json:"pull_request_review_id"`
	User     Actor  `json:"user"`
	Path     string `json:"path"`
	Line     int    `json:"line"`
	Body     string `json:"body"`
}

// ReviewComments lists the comments on lines of a pull request.
func (c *Client) ReviewComments(ctx context.Context, repo string, number int) ([]ReviewComment, error) {
	var out []ReviewComment
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/pulls/%d/comments?per_page=100", repo, number), nil, &out, "")
	return out, err
}

// IssueComment is a comment in the conversation of an issue or pull request.
type IssueComment struct {
	User      Actor     `json:"user"`
	Body      string    `json:"body"`
	CreatedAt time.Time `json:"created_at"`
}

// IssueComments lists the conversation of an issue or pull request.
func (c *Client) IssueComments(ctx context.Context, repo string, number int) ([]IssueComment, error) {
	var out []IssueComment
	err := c.call(ctx, http.MethodGet, fmt.Sprintf("/repos/%s/issues/%d/comments?per_page=100", repo, number), nil, &out, "")
	return out, err
}

// FileContent returns a file at a commit; ErrNotFound if it is not there.
func (c *Client) FileContent(ctx context.Context, repo, path, ref string) ([]byte, error) {
	segments := strings.Split(path, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	var out struct {
		Content  string `json:"content"`
		Encoding string `json:"encoding"`
	}
	if err := c.call(ctx, http.MethodGet, "/repos/"+repo+"/contents/"+strings.Join(segments, "/")+"?ref="+ref, nil, &out, ""); err != nil {
		return nil, err
	}
	if out.Encoding != "base64" {
		return nil, fmt.Errorf("github: %s is too large to read", path)
	}
	return base64.StdEncoding.DecodeString(strings.ReplaceAll(out.Content, "\n", ""))
}
