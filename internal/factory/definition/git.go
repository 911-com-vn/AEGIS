package definition

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// GitHubTokenEnv is the only source of the upstream GitHub token. The token is
// read from the server environment on each operation and is never accepted from
// definitions, the database, or request payloads.
const GitHubTokenEnv = "AEGIS_FACTORY_GITHUB_TOKEN"

// Git adapter defaults (F15 §8, §15 and security findings F2/F4).
const (
	DefaultGitHubAPIBaseURL    = "https://api.github.com"
	DefaultGitTimeout          = 10 * time.Second
	DefaultGitMaxResponseBytes = 4 << 20 // 4 MiB per GitHub JSON response
	DefaultGitMaxFiles         = 2000    // hard cap on files read from a git tree
	gitMaxPathDepth            = 20
	gitMaxPathLength           = 512
	gitMaxRefLength            = 200
)

// Git error codes returned through GitError.Code. They map to the F15 §11
// error matrix: 422 for caller/reachability/tree errors, 502 for upstream ones.
const (
	GitErrCodeRepoInvalid       = "git_repo_invalid"
	GitErrCodeRepoMismatch      = "git_repo_mismatch"
	GitErrCodeRefInvalid        = "git_ref_invalid"
	GitErrCodePathInvalid       = "git_path_invalid"
	GitErrCodeCommitInvalid     = "git_commit_invalid"
	GitErrCodeCommitUnreachable = "git_commit_unreachable"
	GitErrCodeTreeInvalid       = "git_tree_invalid"
	GitErrCodeUpstream          = "git_upstream_error"
)

// GitError is a typed adapter error safe to map to an HTTP response. Its
// message never contains tokens or raw upstream response bodies.
type GitError struct {
	Code       string `json:"code"`
	Message    string `json:"message"`
	HTTPStatus int    `json:"-"`
}

func (e *GitError) Error() string {
	if e == nil {
		return ""
	}
	return e.Code + ": " + e.Message
}

func gitErr(code string, status int, format string, args ...any) *GitError {
	return &GitError{Code: code, Message: fmt.Sprintf(format, args...), HTTPStatus: status}
}

// GitErrorOf extracts a *GitError from err (errors.As wrapper for callers such
// as the HTTP route layer).
func GitErrorOf(err error) (*GitError, bool) {
	var ge *GitError
	if errors.As(err, &ge) {
		return ge, true
	}
	return nil, false
}

var (
	errGitCrossHostRedirect = errors.New("redirect to a different host is blocked")
	errGitTooManyRedirects  = errors.New("too many redirects")
	gitRefAllowedRe         = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
)

func isLowerHex40(s string) bool {
	if len(s) != 40 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

func isASCIIAlnum(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

func validGitHubNamePart(s string, maxLen int) bool {
	if len(s) == 0 || len(s) > maxLen {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !isASCIIAlnum(c) && c != '_' && c != '.' && c != '-' {
			return false
		}
	}
	// Rejects ".", "..", leading/trailing dots and other unsafe edge cases.
	return isASCIIAlnum(s[0]) && isASCIIAlnum(s[len(s)-1])
}

// parseGitHubRepo enforces the F15 §7 repository shape github.com:owner/repo,
// tightened per security finding F4 (no ".", "..", leading/trailing dot,
// whitespace, query/fragment, backslash or other hosts).
func parseGitHubRepo(repo string) (owner, name string, gerr *GitError) {
	const prefix = "github.com:"
	if !strings.HasPrefix(repo, prefix) {
		return "", "", gitErr(GitErrCodeRepoInvalid, http.StatusUnprocessableEntity, "git_repo must be in the form github.com:owner/repo")
	}
	rest := repo[len(prefix):]
	if strings.Count(rest, "/") != 1 {
		return "", "", gitErr(GitErrCodeRepoInvalid, http.StatusUnprocessableEntity, "git_repo must be in the form github.com:owner/repo")
	}
	parts := strings.SplitN(rest, "/", 2)
	owner, name = parts[0], parts[1]
	if !validGitHubNamePart(owner, 39) || !validGitHubNamePart(name, 100) {
		return "", "", gitErr(GitErrCodeRepoInvalid, http.StatusUnprocessableEntity, "git_repo owner or repository name is invalid")
	}
	return owner, name, nil
}

// ValidateGitRepo checks a factory.git_repo value. Route/CLI callers should use
// it before persisting a repo so only github.com:owner/repo is accepted.
func ValidateGitRepo(repo string) error {
	_, _, gerr := parseGitHubRepo(repo)
	if gerr != nil {
		return gerr
	}
	return nil
}

func validateGitRef(ref string) *GitError {
	invalid := func() *GitError {
		return gitErr(GitErrCodeRefInvalid, http.StatusUnprocessableEntity, "git_ref must be a safe branch, tag or ref name")
	}
	if ref == "" || len(ref) > gitMaxRefLength || !gitRefAllowedRe.MatchString(ref) {
		return invalid()
	}
	if strings.HasPrefix(ref, "-") || strings.HasPrefix(ref, "/") || strings.HasSuffix(ref, "/") ||
		strings.HasSuffix(ref, ".") || strings.Contains(ref, "..") || strings.Contains(ref, "//") ||
		strings.Contains(ref, "@{") || strings.HasSuffix(ref, ".lock") {
		return invalid()
	}
	for _, seg := range strings.Split(ref, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") ||
			strings.HasSuffix(seg, ".") || strings.HasSuffix(seg, ".lock") {
			return invalid()
		}
	}
	return nil
}

// ValidateGitRef checks a branch/tag/ref value against the F4 safe subset.
func ValidateGitRef(ref string) error {
	if gerr := validateGitRef(ref); gerr != nil {
		return gerr
	}
	return nil
}

func validateGitCommit(commit string) *GitError {
	if !isLowerHex40(commit) {
		return gitErr(GitErrCodeCommitInvalid, http.StatusUnprocessableEntity, "git commit must be a 40-character lowercase hex SHA")
	}
	return nil
}

// ValidateGitCommit checks that commit is exactly 40 lowercase hex characters.
func ValidateGitCommit(commit string) error {
	if gerr := validateGitCommit(commit); gerr != nil {
		return gerr
	}
	return nil
}

func validateGitTreePath(rel string) string {
	if rel == "" {
		return "empty path"
	}
	if !utf8.ValidString(rel) {
		return "path is not valid UTF-8"
	}
	if len(rel) > gitMaxPathLength {
		return "path exceeds maximum length"
	}
	if msg := checkSafePath(rel); msg != "" {
		return msg
	}
	for i := 0; i < len(rel); i++ {
		c := rel[i]
		if c < 0x20 || c == 0x7f {
			return "path contains control characters"
		}
		if c == ':' {
			return "path contains ':'"
		}
	}
	if strings.Count(rel, "/")+1 > gitMaxPathDepth {
		return "path exceeds maximum depth"
	}
	return ""
}

func validateGitPath(p string) *GitError {
	if p == "" {
		return nil
	}
	if msg := validateGitTreePath(p); msg != "" {
		return gitErr(GitErrCodePathInvalid, http.StatusUnprocessableEntity, "git_path is invalid: %s", msg)
	}
	return nil
}

// ValidateGitPath checks the optional subdirectory (git_path) of a factory repo.
func ValidateGitPath(p string) error {
	if gerr := validateGitPath(p); gerr != nil {
		return gerr
	}
	return nil
}

// GitClient is a minimal GitHub REST client for F15 git-backed definitions.
// The upstream token is read from AEGIS_FACTORY_GITHUB_TOKEN on each call and
// is never stored on the client, taken from a request, or logged.
type GitClient struct {
	baseURL          *url.URL
	baseRaw          string
	httpClient       *http.Client
	timeout          time.Duration
	maxResponseBytes int64
	maxFiles         int
}

// NewGitClient builds the production client pinned to https://api.github.com
// with the F15 10-second timeout.
func NewGitClient() *GitClient {
	c, err := newGitClientWithBaseURL(DefaultGitHubAPIBaseURL, DefaultGitTimeout)
	if err != nil {
		// The default base URL is a package constant and always valid.
		panic(fmt.Sprintf("definition: invalid default GitHub API URL: %v", err))
	}
	return c
}

// NewGitClientWithBaseURL builds a client for a trusted GitHub-compatible API
// base URL. It exists for tests (httptest) and controlled proxies; callers must
// never derive baseURL from a request or definition. Plain http is only allowed
// for loopback test servers.
func NewGitClientWithBaseURL(baseURL string, timeout time.Duration) (*GitClient, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("definition: invalid GitHub API base URL")
	}
	if u.Scheme == "http" {
		host := u.Hostname()
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			return nil, fmt.Errorf("definition: plain http GitHub API base URL is only allowed for loopback hosts")
		}
	}
	return newGitClientWithBaseURL(baseURL, timeout)
}

func newGitClientWithBaseURL(baseURL string, timeout time.Duration) (*GitClient, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Host == "" || (u.Scheme != "https" && u.Scheme != "http") || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil, fmt.Errorf("definition: invalid GitHub API base URL")
	}
	if timeout <= 0 {
		timeout = DefaultGitTimeout
	}
	c := &GitClient{
		baseURL:          u,
		baseRaw:          strings.TrimRight(u.String(), "/"),
		timeout:          timeout,
		maxResponseBytes: DefaultGitMaxResponseBytes,
		maxFiles:         DefaultGitMaxFiles,
	}
	c.httpClient = &http.Client{
		Timeout: timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errGitTooManyRedirects
			}
			if req.URL == nil || req.URL.User != nil ||
				!strings.EqualFold(req.URL.Scheme, u.Scheme) ||
				!strings.EqualFold(req.URL.Host, u.Host) {
				return errGitCrossHostRedirect
			}
			return nil
		},
	}
	return c, nil
}

// readGitHubToken is the single place the upstream token is read. It is only
// read from the server process environment.
func readGitHubToken() string {
	return strings.TrimSpace(os.Getenv(GitHubTokenEnv))
}

func (c *GitClient) apiURL(parts ...string) string {
	return c.baseRaw + "/" + strings.Join(parts, "/")
}

func escapeRefPath(ref string) string {
	segs := strings.Split(ref, "/")
	for i, s := range segs {
		segs[i] = url.PathEscape(s)
	}
	return strings.Join(segs, "/")
}

// getJSON performs one bounded GET. Non-2xx statuses are returned to the caller
// without reading/logging the body; 2xx bodies are decoded into dst.
func (c *GitClient) getJSON(ctx context.Context, token, rawURL string, dst any, maxBytes int64) (int, *GitError) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "failed to build GitHub request")
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	req.Header.Set("User-Agent", "aegis-factory-definition")
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := c.httpClient.Do(req)
	if err != nil {
		switch {
		case errors.Is(err, errGitCrossHostRedirect):
			return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub redirect to a different host was blocked")
		case errors.Is(err, errGitTooManyRedirects):
			return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub redirect limit exceeded")
		case errors.Is(err, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded):
			return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub request timed out")
		default:
			return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub request failed")
		}
	}
	defer resp.Body.Close()

	if maxBytes <= 0 {
		maxBytes = c.maxResponseBytes
	}
	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	if readErr != nil {
		return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "failed to read GitHub response")
	}
	if int64(len(body)) > maxBytes {
		return 0, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub response exceeded size limit")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, nil
	}
	if dst != nil {
		if err := json.Unmarshal(body, dst); err != nil {
			return resp.StatusCode, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub returned invalid JSON")
		}
	}
	return resp.StatusCode, nil
}

func ensureGitStatusOK(status int) *GitError {
	if status >= 200 && status < 300 {
		return nil
	}
	return gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub upstream returned HTTP %d", status)
}

// bindRepo enforces F2: callers must pass the factory.git_repo as expectedRepo,
// and an explicit repo (if any) must match it exactly before any outbound call.
func (c *GitClient) bindRepo(expectedRepo, repo string) (owner, name, full string, gerr *GitError) {
	if expectedRepo == "" {
		return "", "", "", gitErr(GitErrCodeRepoInvalid, http.StatusUnprocessableEntity, "expected repository is required")
	}
	owner, name, gerr = parseGitHubRepo(expectedRepo)
	if gerr != nil {
		return "", "", "", gerr
	}
	if repo != "" && repo != expectedRepo {
		return "", "", "", gitErr(GitErrCodeRepoMismatch, http.StatusUnprocessableEntity, "repository does not match the factory repository")
	}
	return owner, name, expectedRepo, nil
}

func (c *GitClient) resolveRef(ctx context.Context, token, owner, name, ref string) (string, *GitError) {
	if gerr := validateGitRef(ref); gerr != nil {
		return "", gerr
	}
	rawURL := c.apiURL("repos", url.PathEscape(owner), url.PathEscape(name), "commits", escapeRefPath(ref))
	var out struct {
		SHA string `json:"sha"`
	}
	status, gerr := c.getJSON(ctx, token, rawURL, &out, 0)
	if gerr != nil {
		return "", gerr
	}
	if status == http.StatusNotFound {
		return "", gitErr(GitErrCodeRefInvalid, http.StatusUnprocessableEntity, "git_ref was not found in repository")
	}
	if gerr := ensureGitStatusOK(status); gerr != nil {
		return "", gerr
	}
	if !isLowerHex40(out.SHA) {
		return "", gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub returned an invalid commit SHA")
	}
	return out.SHA, nil
}

func (c *GitClient) checkCommitReachable(ctx context.Context, token, owner, name, gitRef, commit string) *GitError {
	baseHead := escapeRefPath(gitRef) + "..." + commit
	rawURL := c.apiURL("repos", url.PathEscape(owner), url.PathEscape(name), "compare", baseHead)
	var out struct {
		Status string `json:"status"`
	}
	status, gerr := c.getJSON(ctx, token, rawURL, &out, 0)
	if gerr != nil {
		return gerr
	}
	if status == http.StatusNotFound {
		return gitErr(GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity, "commit is not reachable from git_ref")
	}
	if gerr := ensureGitStatusOK(status); gerr != nil {
		return gerr
	}
	switch out.Status {
	case "identical", "behind":
		return nil
	case "ahead", "diverged":
		return gitErr(GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity, "commit is not reachable from git_ref (%s)", out.Status)
	default:
		return gitErr(GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity, "commit is not reachable from git_ref")
	}
}

type gitTreeResponse struct {
	SHA       string         `json:"sha"`
	Truncated bool           `json:"truncated"`
	Tree      []gitTreeEntry `json:"tree"`
}

type gitTreeEntry struct {
	Path string `json:"path"`
	Mode string `json:"mode"`
	Type string `json:"type"`
	SHA  string `json:"sha"`
	Size int64  `json:"size"`
}

type gitBlobResponse struct {
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	Size     int64  `json:"size"`
}

func decodeGitBlob(blob gitBlobResponse) ([]byte, *GitError) {
	switch blob.Encoding {
	case "base64", "":
		cleaned := strings.Map(func(r rune) rune {
			switch r {
			case '\n', '\r', ' ', '\t':
				return -1
			}
			return r
		}, blob.Content)
		data, err := base64.StdEncoding.DecodeString(cleaned)
		if err != nil {
			return nil, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub returned invalid base64 blob content")
		}
		return data, nil
	case "utf-8":
		return []byte(blob.Content), nil
	default:
		return nil, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub returned an unsupported blob encoding")
	}
}

// GitDefinitionRequest is the input for ValidateGit. ExpectedRepo is the
// factory.git_repo and GitRef is the factory.git_ref used for reachability.
// Either Commit (apply, pinned) or Ref (validate/sync, resolved server-side) is
// used; Ref defaults to GitRef when Commit is empty.
type GitDefinitionRequest struct {
	ExpectedRepo string
	Repo         string
	GitRef       string
	GitPath      string
	Ref          string
	Commit       string
	Options      Options
}

// GitDefinition is the pinned result of reading and validating a definition
// tree from GitHub at one commit.
type GitDefinition struct {
	Repo        string       `json:"repo"`
	Ref         string       `json:"ref,omitempty"`
	Commit      string       `json:"commit"`
	GitPath     string       `json:"git_path,omitempty"`
	Files       []File       `json:"-"`
	Result      *Result      `json:"validation,omitempty"`
	Diagnostics []Diagnostic `json:"diagnostics,omitempty"`
}

// ValidateGit resolves the ref server-side (unless a pinned commit is given),
// verifies the commit is reachable from the factory git_ref via the compare
// API (status identical or behind), fetches the tree at that exact commit,
// converts it into safe Files, and runs the shared Parse/validate pipeline.
// Definition-invalid results are returned as def.Result (OK=false), not as an
// error; transport, reachability and tree-integrity failures return *GitError.
func (c *GitClient) ValidateGit(ctx context.Context, req GitDefinitionRequest) (*GitDefinition, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	owner, name, repoFull, gerr := c.bindRepo(req.ExpectedRepo, req.Repo)
	if gerr != nil {
		return nil, gerr
	}
	if gerr := validateGitRef(req.GitRef); gerr != nil {
		return nil, gerr
	}
	if gerr := validateGitPath(req.GitPath); gerr != nil {
		return nil, gerr
	}
	refForResult := req.Ref
	if refForResult == "" {
		refForResult = req.GitRef
	}
	if gerr := validateGitRef(refForResult); gerr != nil {
		return nil, gerr
	}

	token := readGitHubToken()

	commit := req.Commit
	if commit != "" {
		if gerr := validateGitCommit(commit); gerr != nil {
			return nil, gerr
		}
	} else {
		var rg *GitError
		commit, rg = c.resolveRef(ctx, token, owner, name, refForResult)
		if rg != nil {
			return nil, rg
		}
	}
	if gerr := c.checkCommitReachable(ctx, token, owner, name, req.GitRef, commit); gerr != nil {
		return nil, gerr
	}

	def, gerr := c.fetchDefinitionAtCommit(ctx, token, owner, name, repoFull, refForResult, commit, req.GitPath, req.Options)
	if gerr != nil {
		return nil, gerr
	}
	return def, nil
}

// GitSyncStatus is the outcome of comparing the upstream git commit with
// active.git_commit, as consumed by the sync route.
type GitSyncStatus string

const (
	GitSyncChanged       GitSyncStatus = "changed"
	GitSyncUnchanged     GitSyncStatus = "unchanged"
	GitSyncInvalid       GitSyncStatus = "invalid"
	GitSyncUpstreamError GitSyncStatus = "upstream-error"
)

// GitSyncRequest is the input for Sync. ActiveCommit is active.git_commit.
// Ref optionally overrides which ref is resolved (default GitRef); the resolved
// commit must still be reachable from the pinned factory GitRef.
type GitSyncRequest struct {
	ExpectedRepo string
	Repo         string
	GitRef       string
	GitPath      string
	Ref          string
	ActiveCommit string
	Options      Options
}

// GitSyncResult is the sync decision for the route layer. On status
// upstream-error, Err carries the typed code/status (for example
// git_commit_unreachable 422 or git_upstream_error 502) and the caller must
// leave the active pointer untouched.
type GitSyncResult struct {
	Status      GitSyncStatus `json:"status"`
	Repo        string        `json:"repo,omitempty"`
	Ref         string        `json:"ref,omitempty"`
	Commit      string        `json:"commit,omitempty"`
	SHA256      string        `json:"sha256,omitempty"`
	Files       []File        `json:"-"`
	Validation  *Result       `json:"validation,omitempty"`
	Diagnostics []Diagnostic  `json:"diagnostics,omitempty"`
	Err         *GitError     `json:"error,omitempty"`
}

// HTTPStatus suggests the status the route should return for this sync result.
func (r GitSyncResult) HTTPStatus() int {
	switch r.Status {
	case GitSyncUnchanged, GitSyncChanged:
		return http.StatusOK
	case GitSyncInvalid:
		return http.StatusUnprocessableEntity
	default:
		if r.Err != nil && r.Err.HTTPStatus != 0 {
			return r.Err.HTTPStatus
		}
		return http.StatusBadGateway
	}
}

func gitSyncFailed(gerr *GitError, repo, ref, commit string) GitSyncResult {
	return GitSyncResult{
		Status: GitSyncUpstreamError,
		Repo:   repo,
		Ref:    ref,
		Commit: commit,
		Err:    gerr,
	}
}

// Sync resolves the target ref server-side, checks reachability from the
// pinned factory GitRef, compares the commit with active.git_commit, and
// validates the tree at that exact commit. The four statuses are changed,
// unchanged, invalid (validation report attached) and upstream-error. It never
// mutates any active pointer; the route layer owns persistence.
func (c *GitClient) Sync(ctx context.Context, req GitSyncRequest) GitSyncResult {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	owner, name, repoFull, gerr := c.bindRepo(req.ExpectedRepo, req.Repo)
	if gerr != nil {
		return gitSyncFailed(gerr, "", "", "")
	}
	if gerr := validateGitRef(req.GitRef); gerr != nil {
		return gitSyncFailed(gerr, repoFull, "", "")
	}
	if gerr := validateGitPath(req.GitPath); gerr != nil {
		return gitSyncFailed(gerr, repoFull, "", "")
	}
	resolveRefName := req.Ref
	if resolveRefName == "" {
		resolveRefName = req.GitRef
	}
	if gerr := validateGitRef(resolveRefName); gerr != nil {
		return gitSyncFailed(gerr, repoFull, resolveRefName, "")
	}
	if req.ActiveCommit != "" {
		if gerr := validateGitCommit(req.ActiveCommit); gerr != nil {
			return gitSyncFailed(gerr, repoFull, resolveRefName, "")
		}
	}

	token := readGitHubToken()

	commit, gerr := c.resolveRef(ctx, token, owner, name, resolveRefName)
	if gerr != nil {
		return gitSyncFailed(gerr, repoFull, resolveRefName, "")
	}
	if gerr := c.checkCommitReachable(ctx, token, owner, name, req.GitRef, commit); gerr != nil {
		return gitSyncFailed(gerr, repoFull, resolveRefName, commit)
	}
	if req.ActiveCommit != "" && commit == req.ActiveCommit {
		return GitSyncResult{
			Status: GitSyncUnchanged,
			Repo:   repoFull,
			Ref:    resolveRefName,
			Commit: commit,
		}
	}

	def, gerr := c.fetchDefinitionAtCommit(ctx, token, owner, name, repoFull, resolveRefName, commit, req.GitPath, req.Options)
	if gerr != nil {
		return gitSyncFailed(gerr, repoFull, resolveRefName, commit)
	}
	if def.Result == nil || !def.Result.OK {
		sha := ""
		if def.Result != nil {
			sha = def.Result.SHA256
		}
		return GitSyncResult{
			Status:      GitSyncInvalid,
			Repo:        repoFull,
			Ref:         resolveRefName,
			Commit:      commit,
			SHA256:      sha,
			Validation:  def.Result,
			Diagnostics: def.Diagnostics,
		}
	}
	return GitSyncResult{
		Status:      GitSyncChanged,
		Repo:        repoFull,
		Ref:         resolveRefName,
		Commit:      commit,
		SHA256:      def.Result.SHA256,
		Files:       def.Files,
		Validation:  def.Result,
		Diagnostics: def.Diagnostics,
	}
}

func (c *GitClient) failedValidationDefinition(repo, ref, commit, gitPath string, diags []Diagnostic, opts Options) *GitDefinition {
	sorted, truncated := sortAndCapDiagnostics(diags, opts.MaxErrors)
	if sorted == nil {
		sorted = []Diagnostic{}
	}
	res := &Result{
		OK:               false,
		ValidatorVersion: ValidatorVersion,
		Diagnostics:      sorted,
		Truncated:        truncated,
	}
	return &GitDefinition{
		Repo:        repo,
		Ref:         ref,
		Commit:      commit,
		GitPath:     gitPath,
		Result:      res,
		Diagnostics: sorted,
	}
}

func (c *GitClient) fetchDefinitionAtCommit(ctx context.Context, token, owner, name, repoFull, refUsed, commit, gitPath string, opts Options) (*GitDefinition, *GitError) {
	opts = opts.withDefaults()

	rawURL := c.apiURL("repos", url.PathEscape(owner), url.PathEscape(name), "git", "trees", commit) + "?recursive=1"
	var treeResp gitTreeResponse
	status, gerr := c.getJSON(ctx, token, rawURL, &treeResp, 0)
	if gerr != nil {
		return nil, gerr
	}
	if gerr := ensureGitStatusOK(status); gerr != nil {
		return nil, gerr
	}
	if treeResp.Truncated {
		return nil, gitErr(GitErrCodeTreeInvalid, http.StatusUnprocessableEntity, "GitHub tree response is truncated; refusing a partial definition")
	}

	prefix := ""
	if gitPath != "" {
		prefix = gitPath + "/"
	}

	type candidate struct {
		rel  string
		sha  string
		size int64
	}
	var candidates []candidate
	seen := make(map[string]bool)
	var diags []Diagnostic
	var totalDeclared int64
	tooMany := false

	for _, e := range treeResp.Tree {
		var rel string
		if gitPath != "" {
			if e.Path == gitPath {
				if e.Type == "tree" {
					continue
				}
				return nil, gitErr(GitErrCodePathInvalid, http.StatusUnprocessableEntity, "git_path must reference a directory")
			}
			if !strings.HasPrefix(e.Path, prefix) {
				continue
			}
			rel = strings.TrimPrefix(e.Path, prefix)
		} else {
			rel = e.Path
		}
		if rel == "" || e.Type == "tree" {
			continue
		}
		if e.Type == "commit" || e.Mode == "160000" {
			diags = append(diags, newError(ErrTreePathUnsafe, rel, 1, 1, "", "submodule entries are not allowed in factory definitions"))
			continue
		}
		if e.Mode == "120000" {
			diags = append(diags, newError(ErrTreeSymlink, rel, 1, 1, "", "symlink entries are not allowed in factory definitions"))
			continue
		}
		if e.Type != "blob" || (e.Mode != "100644" && e.Mode != "100755") {
			diags = append(diags, newError(ErrTreePathUnsafe, rel, 1, 1, "", "only regular file entries are allowed in factory definitions"))
			continue
		}
		if msg := validateGitTreePath(rel); msg != "" {
			diags = append(diags, newError(ErrTreePathUnsafe, rel, 1, 1, "", msg))
			continue
		}
		if seen[rel] {
			diags = append(diags, newError(ErrTreePathUnsafe, rel, 1, 1, "", "duplicate path in git tree"))
			continue
		}
		seen[rel] = true
		if !isLowerHex40(e.SHA) {
			return nil, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub tree contains an invalid blob SHA")
		}
		if e.Size < 0 {
			return nil, gitErr(GitErrCodeUpstream, http.StatusBadGateway, "GitHub tree contains an invalid file size")
		}
		if len(candidates) >= c.maxFiles {
			tooMany = true
			break
		}
		if e.Size > int64(opts.MaxFileBytes) {
			diags = append(diags, newError(ErrTreeTooLarge, rel, 1, 1, "", fmt.Sprintf("file exceeds max size of %d bytes", opts.MaxFileBytes)))
			continue
		}
		totalDeclared += e.Size
		candidates = append(candidates, candidate{rel: rel, sha: e.SHA, size: e.Size})
	}

	if tooMany {
		diags = append(diags, newError(ErrTreeTooLarge, "factory.yaml", 1, 1, "", fmt.Sprintf("git tree exceeds max file count of %d", c.maxFiles)))
		return c.failedValidationDefinition(repoFull, refUsed, commit, gitPath, diags, opts), nil
	}
	if totalDeclared > int64(opts.MaxTreeBytes) {
		diags = append(diags, newError(ErrTreeTooLarge, "factory.yaml", 1, 1, "", fmt.Sprintf("git tree exceeds max size of %d bytes", opts.MaxTreeBytes)))
		return c.failedValidationDefinition(repoFull, refUsed, commit, gitPath, diags, opts), nil
	}

	var files []File
	totalDownloaded := 0
	blobResponseLimit := c.maxResponseBytes
	if need := int64(opts.MaxFileBytes)*2 + 64*1024; need > blobResponseLimit {
		blobResponseLimit = need
	}
	for _, cand := range candidates {
		blobURL := c.apiURL("repos", url.PathEscape(owner), url.PathEscape(name), "git", "blobs", cand.sha)
		var blob gitBlobResponse
		status, gerr := c.getJSON(ctx, token, blobURL, &blob, blobResponseLimit)
		if gerr != nil {
			return nil, gerr
		}
		if gerr := ensureGitStatusOK(status); gerr != nil {
			return nil, gerr
		}
		data, derr := decodeGitBlob(blob)
		if derr != nil {
			return nil, derr
		}
		if len(data) > opts.MaxFileBytes {
			diags = append(diags, newError(ErrTreeTooLarge, cand.rel, 1, 1, "", fmt.Sprintf("file exceeds max size of %d bytes", opts.MaxFileBytes)))
			continue
		}
		if totalDownloaded+len(data) > opts.MaxTreeBytes {
			diags = append(diags, newError(ErrTreeTooLarge, cand.rel, 1, 1, "", fmt.Sprintf("tree exceeds max size of %d bytes", opts.MaxTreeBytes)))
			break
		}
		totalDownloaded += len(data)
		if !utf8.Valid(data) {
			diags = append(diags, newError(ErrFileNotUTF8, cand.rel, 1, 1, "", "file content is not valid UTF-8"))
			continue
		}
		files = append(files, File{Path: cand.rel, Content: string(data)})
	}

	tree, parseDiags := parseFiles(files, opts)
	initial := make([]Diagnostic, 0, len(diags)+len(parseDiags))
	initial = append(initial, diags...)
	initial = append(initial, parseDiags...)
	res, sortedDiags := validateTree(tree, initial, opts)
	var outFiles []File
	if tree != nil {
		outFiles = tree.Files
	}
	return &GitDefinition{
		Repo:        repoFull,
		Ref:         refUsed,
		Commit:      commit,
		GitPath:     gitPath,
		Files:       outFiles,
		Result:      res,
		Diagnostics: sortedDiags,
	}, nil
}
