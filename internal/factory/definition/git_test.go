package definition

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

const (
	testGitRepo      = "github.com:acme/demo"
	testGitCommitC1  = "1111111111111111111111111111111111111111"
	testGitCommitC2  = "2222222222222222222222222222222222222222"
	testGitCommitC3  = "3333333333333333333333333333333333333333"
	testGitCommitC0  = "0000000000000000000000000000000000000000"
	testGitCommitHex = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
)

func stubBlobID(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:20])
}

type stubGitCommit struct {
	entries   []gitTreeEntry
	blobs     map[string][]byte
	truncated bool
}

type stubGitHub struct {
	t     *testing.T
	owner string
	repo  string
	token string

	server *httptest.Server

	mu            sync.Mutex
	refs          map[string]string
	commits       map[string]*stubGitCommit
	compare       map[string]string
	compare404    map[string]bool
	commitStatus  int
	compareStatus int
	treeStatus    int
	blobStatus    int
	delay         time.Duration
	authSeen      []string
	paths         []string
	treeRequests  []string
	blobRequests  []string
}

func newStubGitHub(t *testing.T, token string) *stubGitHub {
	t.Helper()
	s := &stubGitHub{
		t:          t,
		owner:      "acme",
		repo:       "demo",
		token:      token,
		refs:       make(map[string]string),
		commits:    make(map[string]*stubGitCommit),
		compare:    make(map[string]string),
		compare404: make(map[string]bool),
	}
	s.server = httptest.NewServer(http.HandlerFunc(s.serveHTTP))
	t.Cleanup(s.server.Close)
	return s
}

func stubEntries(files map[string]string) ([]gitTreeEntry, map[string][]byte) {
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	entries := make([]gitTreeEntry, 0, len(keys))
	blobs := make(map[string][]byte, len(keys))
	for _, k := range keys {
		data := []byte(files[k])
		id := stubBlobID(data)
		entries = append(entries, gitTreeEntry{Path: k, Mode: "100644", Type: "blob", SHA: id, Size: int64(len(data))})
		blobs[id] = data
	}
	return entries, blobs
}

func (s *stubGitHub) addCommit(sha string, files map[string]string) {
	entries, blobs := stubEntries(files)
	s.addRawCommit(sha, entries, blobs, false)
}

func (s *stubGitHub) addRawCommit(sha string, entries []gitTreeEntry, blobs map[string][]byte, truncated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := make(map[string][]byte, len(blobs))
	for k, v := range blobs {
		cp[k] = append([]byte(nil), v...)
	}
	s.commits[sha] = &stubGitCommit{
		entries:   append([]gitTreeEntry(nil), entries...),
		blobs:     cp,
		truncated: truncated,
	}
}

func (s *stubGitHub) setRef(ref, sha string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.refs[ref] = sha
}

func (s *stubGitHub) setCompare(base, head, status string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compare[base+"..."+head] = status
}

func (s *stubGitHub) setCompare404(base, head string, notFound bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compare404[base+"..."+head] = notFound
}

func (s *stubGitHub) setCommitStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.commitStatus = code
}

func (s *stubGitHub) setCompareStatus(code int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.compareStatus = code
}

func (s *stubGitHub) setDelay(d time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.delay = d
}

func (s *stubGitHub) requestCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.paths)
}

func (s *stubGitHub) authSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.authSeen...)
}

func (s *stubGitHub) treeRequestsSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.treeRequests...)
}

func (s *stubGitHub) blobRequestsSnapshot() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.blobRequests...)
}

func stubWriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func wrapStubBase64(s string) string {
	if len(s) <= 60 {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i += 60 {
		if i > 0 {
			b.WriteByte('\n')
		}
		end := i + 60
		if end > len(s) {
			end = len(s)
		}
		b.WriteString(s[i:end])
	}
	return b.String()
}

func (s *stubGitHub) serveHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	s.authSeen = append(s.authSeen, r.Header.Get("Authorization"))
	s.paths = append(s.paths, r.URL.Path)
	delay := s.delay
	s.mu.Unlock()

	if delay > 0 {
		select {
		case <-time.After(delay):
		case <-r.Context().Done():
			return
		}
	}
	if r.Method != http.MethodGet {
		stubWriteJSON(w, http.StatusMethodNotAllowed, map[string]string{"message": "method not allowed"})
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 4 || parts[0] != "repos" || parts[1] != s.owner || parts[2] != s.repo {
		stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
		return
	}
	rest := parts[3:]

	switch {
	case rest[0] == "commits" && len(rest) >= 2:
		ref := strings.Join(rest[1:], "/")
		s.mu.Lock()
		statusOverride := s.commitStatus
		sha, ok := s.refs[ref]
		if !ok {
			if _, exists := s.commits[ref]; exists {
				sha, ok = ref, true
			}
		}
		s.mu.Unlock()
		if statusOverride != 0 {
			stubWriteJSON(w, statusOverride, map[string]string{"message": "upstream failure"})
			return
		}
		if !ok {
			stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "ref not found"})
			return
		}
		stubWriteJSON(w, http.StatusOK, map[string]string{"sha": sha})

	case rest[0] == "compare" && len(rest) >= 2:
		key := strings.Join(rest[1:], "/")
		s.mu.Lock()
		statusOverride := s.compareStatus
		forced, hasForced := s.compare[key]
		notFound := s.compare404[key]
		s.mu.Unlock()
		if statusOverride != 0 {
			stubWriteJSON(w, statusOverride, map[string]string{"message": "upstream failure"})
			return
		}
		if notFound {
			stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
			return
		}
		if !hasForced {
			forced = "behind"
		}
		stubWriteJSON(w, http.StatusOK, map[string]string{"status": forced})

	case rest[0] == "git" && len(rest) >= 3 && rest[1] == "trees":
		sha := rest[2]
		s.mu.Lock()
		statusOverride := s.treeStatus
		c := s.commits[sha]
		if c != nil {
			s.treeRequests = append(s.treeRequests, sha)
		}
		var truncated bool
		var entries []gitTreeEntry
		if c != nil {
			truncated = c.truncated
			entries = append([]gitTreeEntry(nil), c.entries...)
		}
		s.mu.Unlock()
		if statusOverride != 0 {
			stubWriteJSON(w, statusOverride, map[string]string{"message": "upstream failure"})
			return
		}
		if c == nil {
			stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "tree not found"})
			return
		}
		stubWriteJSON(w, http.StatusOK, gitTreeResponse{SHA: sha, Truncated: truncated, Tree: entries})

	case rest[0] == "git" && len(rest) >= 3 && rest[1] == "blobs":
		sha := rest[2]
		s.mu.Lock()
		s.blobRequests = append(s.blobRequests, sha)
		statusOverride := s.blobStatus
		var data []byte
		found := false
		for _, c := range s.commits {
			if b, ok := c.blobs[sha]; ok {
				data = append([]byte(nil), b...)
				found = true
				break
			}
		}
		s.mu.Unlock()
		if statusOverride != 0 {
			stubWriteJSON(w, statusOverride, map[string]string{"message": "upstream failure"})
			return
		}
		if !found {
			stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "blob not found"})
			return
		}
		stubWriteJSON(w, http.StatusOK, gitBlobResponse{
			Content:  wrapStubBase64(base64.StdEncoding.EncodeToString(data)),
			Encoding: "base64",
			Size:     int64(len(data)),
		})

	default:
		stubWriteJSON(w, http.StatusNotFound, map[string]string{"message": "not found"})
	}
}

func loadMinimalFixture(t *testing.T) map[string]string {
	t.Helper()
	out := make(map[string]string, 2)
	for _, p := range []string{"factory.yaml", "workers/foreman/worker.md"} {
		b, err := os.ReadFile(filepath.Join("testdata", "valid", "minimal", filepath.FromSlash(p)))
		if err != nil {
			t.Fatalf("read fixture %s: %v", p, err)
		}
		out[p] = string(b)
	}
	return out
}

func mustGitError(t *testing.T, err error, wantCode string, wantStatus int) *GitError {
	t.Helper()
	if err == nil {
		t.Fatalf("expected GitError %s (%d), got nil", wantCode, wantStatus)
	}
	ge, ok := GitErrorOf(err)
	if !ok {
		t.Fatalf("expected *GitError, got %T: %v", err, err)
	}
	if ge.Code != wantCode || ge.HTTPStatus != wantStatus {
		t.Fatalf("got code=%s status=%d message=%q, want code=%s status=%d", ge.Code, ge.HTTPStatus, ge.Message, wantCode, wantStatus)
	}
	return ge
}

func diagnosticsContain(diags []Diagnostic, code, path string) bool {
	for _, d := range diags {
		if d.Code == code && (path == "" || d.Path == path) {
			return true
		}
	}
	return false
}

func TestGitValidateAndApplyCommit(t *testing.T) {
	const token = "stub-env-token-123"
	t.Setenv(GitHubTokenEnv, token)

	stub := newStubGitHub(t, token)
	files := loadMinimalFixture(t)
	stub.addCommit(testGitCommitC1, files)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	// Validate by ref: ref must be resolved server-side to C1.
	def, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
	})
	if err != nil {
		t.Fatalf("ValidateGit by ref: %v", err)
	}
	if def.Commit != testGitCommitC1 || def.Repo != testGitRepo || def.Ref != "main" {
		t.Fatalf("unexpected definition identity: repo=%q ref=%q commit=%q", def.Repo, def.Ref, def.Commit)
	}
	if def.Result == nil || !def.Result.OK || len(def.Diagnostics) != 0 {
		t.Fatalf("expected valid definition, result=%+v diags=%+v", def.Result, def.Diagnostics)
	}
	if len(def.Files) != 2 {
		t.Fatalf("expected 2 files, got %d", len(def.Files))
	}
	wantHash := Hash([]File{
		{Path: "factory.yaml", Content: files["factory.yaml"]},
		{Path: "workers/foreman/worker.md", Content: files["workers/foreman/worker.md"]},
	})
	if def.Result.SHA256 != wantHash || Hash(def.Files) != wantHash {
		t.Fatalf("sha mismatch: result=%s files=%s want=%s", def.Result.SHA256, Hash(def.Files), wantHash)
	}
	trees := stub.treeRequestsSnapshot()
	if len(trees) != 1 || trees[0] != testGitCommitC1 {
		t.Fatalf("tree must be fetched at resolved commit %s, got %v", testGitCommitC1, trees)
	}
	if got := len(stub.blobRequestsSnapshot()); got != 2 {
		t.Fatalf("expected 2 blob fetches, got %d", got)
	}
	for _, auth := range stub.authSnapshot() {
		if auth != "Bearer "+token {
			t.Fatalf("unexpected Authorization header sent to stub: %q", auth)
		}
	}

	// Apply with pinned commit C1.
	defApply, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Commit:       testGitCommitC1,
	})
	if err != nil {
		t.Fatalf("ValidateGit pinned commit: %v", err)
	}
	if defApply.Commit != testGitCommitC1 || defApply.Result == nil || !defApply.Result.OK {
		t.Fatalf("apply validation failed: %+v", defApply)
	}
	if defApply.Result.SHA256 != wantHash {
		t.Fatalf("pinned commit sha mismatch: got %s want %s", defApply.Result.SHA256, wantHash)
	}
	trees = stub.treeRequestsSnapshot()
	if len(trees) != 2 || trees[1] != testGitCommitC1 {
		t.Fatalf("pinned apply must fetch tree at %s, got %v", testGitCommitC1, trees)
	}

	// Expected repo mismatch (F2) must be refused before any outbound call.
	before := stub.requestCount()
	_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: "github.com:acme/allowed",
		Repo:         testGitRepo,
		GitRef:       "main",
	})
	mustGitError(t, err, GitErrCodeRepoMismatch, http.StatusUnprocessableEntity)
	if stub.requestCount() != before {
		t.Fatalf("repo mismatch must not call upstream; requests %d -> %d", before, stub.requestCount())
	}

	// git_path subdirectory support: files are returned relative to the root.
	subFiles := make(map[string]string, len(files))
	for p, c := range files {
		subFiles["factories/demo/"+p] = c
	}
	stub.addCommit(testGitCommitC3, subFiles)
	defSub, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Commit:       testGitCommitC3,
		GitPath:      "factories/demo",
	})
	if err != nil {
		t.Fatalf("ValidateGit with git_path: %v", err)
	}
	if defSub.Result == nil || !defSub.Result.OK || len(defSub.Files) != 2 {
		t.Fatalf("git_path validation failed: result=%+v files=%d", defSub.Result, len(defSub.Files))
	}
	if defSub.Files[0].Path != "factory.yaml" {
		t.Fatalf("git_path files must be relative to subdir, got %q", defSub.Files[0].Path)
	}
	if defSub.Result.SHA256 != wantHash {
		t.Fatalf("git_path sha mismatch: got %s want %s", defSub.Result.SHA256, wantHash)
	}
}

func TestGitUnreachableCommitRejected(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "")
	stub := newStubGitHub(t, "")
	files := loadMinimalFixture(t)
	stub.addCommit(testGitCommitC1, files)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	for _, status := range []string{"ahead", "diverged"} {
		stub.setCompare("main", testGitCommitC1, status)
		_, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
		})
		ge := mustGitError(t, err, GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity)
		if !strings.Contains(ge.Message, status) {
			t.Fatalf("expected status %s in message, got %q", status, ge.Message)
		}
	}
	if got := len(stub.treeRequestsSnapshot()); got != 0 {
		t.Fatalf("unreachable commit must not fetch tree, got %d tree requests", got)
	}

	// Compare 404 means the commit is unknown to the repo: unreachable (422).
	stub.setCompare404("main", testGitCommitC1, true)
	_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Commit:       testGitCommitC1,
	})
	mustGitError(t, err, GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity)

	// Resolving a ref that points at an unreachable commit is also rejected.
	stub.setCompare404("main", testGitCommitC1, false)
	stub.setCompare("main", testGitCommitC1, "ahead")
	_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Ref:          "main",
	})
	mustGitError(t, err, GitErrCodeCommitUnreachable, http.StatusUnprocessableEntity)
	if got := len(stub.treeRequestsSnapshot()); got != 0 {
		t.Fatalf("unreachable ref commit must not fetch tree, got %d tree requests", got)
	}

	// Uppercase or short SHAs are rejected before any upstream call.
	before := stub.requestCount()
	for _, bad := range []string{strings.ToUpper(testGitCommitHex), testGitCommitHex[:39], "zzzz" + testGitCommitHex[4:], ""} {
		if bad == "" {
			continue
		}
		_, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       bad,
		})
		mustGitError(t, err, GitErrCodeCommitInvalid, http.StatusUnprocessableEntity)
	}
	if stub.requestCount() != before {
		t.Fatalf("invalid commit must be rejected before upstream, requests %d -> %d", before, stub.requestCount())
	}
}

func TestGitRefMovePinsCommit(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "")
	stub := newStubGitHub(t, "")

	c1Files := loadMinimalFixture(t)
	c1Files["factory.yaml"] = strings.Replace(c1Files["factory.yaml"], "Base fixture factory definition.", "First commit description.", 1)
	c2Files := loadMinimalFixture(t)
	c2Files["factory.yaml"] = strings.Replace(c2Files["factory.yaml"], "Base fixture factory definition.", "Second commit description.", 1)
	if c1Files["factory.yaml"] == c2Files["factory.yaml"] {
		t.Fatal("test setup: descriptions must differ")
	}
	stub.addCommit(testGitCommitC1, c1Files)
	stub.addCommit(testGitCommitC2, c2Files)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	// Validate resolves main -> C1.
	validated, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
	})
	if err != nil {
		t.Fatalf("validate C1: %v", err)
	}
	if validated.Commit != testGitCommitC1 || !validated.Result.OK {
		t.Fatalf("expected valid C1, got commit=%s result=%+v", validated.Commit, validated.Result)
	}
	wantC1Hash := validated.Result.SHA256

	// The branch moves between validate and apply.
	stub.setRef("main", testGitCommitC2)

	// Apply uses the pinned commit C1 even though main now points to C2.
	applied, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Commit:       testGitCommitC1,
	})
	if err != nil {
		t.Fatalf("apply pinned C1 after ref move: %v", err)
	}
	if applied.Commit != testGitCommitC1 || applied.Result == nil || !applied.Result.OK {
		t.Fatalf("pinned apply failed: %+v", applied)
	}
	if applied.Result.SHA256 != wantC1Hash {
		t.Fatalf("pinned apply returned different bytes: got %s want %s", applied.Result.SHA256, wantC1Hash)
	}
	joined := ""
	for _, f := range applied.Files {
		joined += f.Content
	}
	if !strings.Contains(joined, "First commit description.") || strings.Contains(joined, "Second commit description.") {
		t.Fatalf("pinned apply did not fetch C1 bytes")
	}
	for _, req := range stub.treeRequestsSnapshot() {
		if req == testGitCommitC2 {
			t.Fatalf("pinned apply must not fetch tree at moved commit C2: %v", stub.treeRequestsSnapshot())
		}
	}

	// A fresh validate by ref resolves the new tip C2.
	moved, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Ref:          "main",
	})
	if err != nil {
		t.Fatalf("validate after ref move: %v", err)
	}
	if moved.Commit != testGitCommitC2 || moved.Result == nil || !moved.Result.OK {
		t.Fatalf("expected valid C2, got commit=%s result=%+v", moved.Commit, moved.Result)
	}
	if moved.Result.SHA256 == wantC1Hash {
		t.Fatalf("expected different content hash for C2")
	}
}

func TestGitSyncOutcomes(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "")
	stub := newStubGitHub(t, "")

	validFiles := loadMinimalFixture(t)
	invalidFiles := loadMinimalFixture(t)
	invalidFiles["factory.yaml"] = strings.Replace(invalidFiles["factory.yaml"], "schemaVersion: \"0.2.0\"", "schemaVersion: \"0.1\"", 1)
	if invalidFiles["factory.yaml"] == validFiles["factory.yaml"] {
		t.Fatal("test setup: invalid fixture must differ")
	}
	stub.addCommit(testGitCommitC1, validFiles)
	stub.addCommit(testGitCommitC2, validFiles)
	stub.addCommit(testGitCommitC3, invalidFiles)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	// unchanged: resolved commit equals active.git_commit, no tree fetch.
	res := client.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		ActiveCommit: testGitCommitC1,
	})
	if res.Status != GitSyncUnchanged || res.Commit != testGitCommitC1 || len(res.Files) != 0 {
		t.Fatalf("unchanged sync mismatch: %+v", res)
	}
	if res.HTTPStatus() != http.StatusOK {
		t.Fatalf("unchanged HTTPStatus = %d", res.HTTPStatus())
	}
	if got := len(stub.treeRequestsSnapshot()); got != 0 {
		t.Fatalf("unchanged sync must not fetch tree, got %d", got)
	}

	// changed: active commit differs -> validated files and hash returned.
	res = client.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		ActiveCommit: testGitCommitC0,
	})
	if res.Status != GitSyncChanged || res.Commit != testGitCommitC1 || res.Validation == nil || !res.Validation.OK {
		t.Fatalf("changed sync mismatch: %+v", res)
	}
	if len(res.Files) != 2 || res.SHA256 != Hash(res.Files) || res.SHA256 == "" {
		t.Fatalf("changed sync files/hash mismatch: files=%d sha=%s", len(res.Files), res.SHA256)
	}
	if res.HTTPStatus() != http.StatusOK {
		t.Fatalf("changed HTTPStatus = %d", res.HTTPStatus())
	}

	// invalid: active stays untouched; validation report attached.
	stub.setRef("main", testGitCommitC3)
	res = client.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		ActiveCommit: testGitCommitC1,
	})
	if res.Status != GitSyncInvalid || res.Validation == nil || res.Validation.OK || len(res.Diagnostics) == 0 {
		t.Fatalf("invalid sync mismatch: %+v", res)
	}
	if res.Files != nil {
		t.Fatalf("invalid sync must not return apply-ready files")
	}
	if res.HTTPStatus() != http.StatusUnprocessableEntity {
		t.Fatalf("invalid HTTPStatus = %d", res.HTTPStatus())
	}

	// ref override resolves another branch, but reachability is checked against
	// the pinned factory git_ref (main).
	stub.setRef("feature", testGitCommitC2)
	stub.setCompare("main", testGitCommitC2, "ahead")
	res = client.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		Ref:          "feature",
		ActiveCommit: testGitCommitC0,
	})
	if res.Status != GitSyncUpstreamError || res.Err == nil || res.Err.Code != GitErrCodeCommitUnreachable || res.Err.HTTPStatus != http.StatusUnprocessableEntity {
		t.Fatalf("ref override must still be reachable from main: %+v", res)
	}
	if res.HTTPStatus() != http.StatusUnprocessableEntity {
		t.Fatalf("unreachable sync HTTPStatus = %d", res.HTTPStatus())
	}
}

func TestGitUpstreamErrorDoesNotChangeActive(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "")
	stub := newStubGitHub(t, "")
	validFiles := loadMinimalFixture(t)
	stub.addCommit(testGitCommitC1, validFiles)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	// Model the route's active pointer; the adapter must report upstream-error
	// so the route leaves this state unchanged.
	type activeState struct {
		commit string
		sha    string
		seq    int
	}
	active := activeState{commit: testGitCommitC2, sha: "active-sha", seq: 7}
	stub.setCommitStatus(http.StatusBadGateway)
	res := client.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		ActiveCommit: active.commit,
	})
	if res.Status != GitSyncUpstreamError || res.Err == nil {
		t.Fatalf("expected upstream-error, got %+v", res)
	}
	if res.Err.Code != GitErrCodeUpstream || res.Err.HTTPStatus != http.StatusBadGateway || res.HTTPStatus() != http.StatusBadGateway {
		t.Fatalf("unexpected upstream error mapping: %+v", res.Err)
	}
	if res.Validation != nil || res.Files != nil || res.Commit != "" {
		t.Fatalf("upstream error must not return candidate data: %+v", res)
	}
	if active != (activeState{commit: testGitCommitC2, sha: "active-sha", seq: 7}) {
		t.Fatalf("simulated active changed on upstream error: %+v", active)
	}

	// Upstream timeout must also map to 502 quickly (configured timeout).
	stub.setCommitStatus(0)
	stub.setDelay(300 * time.Millisecond)
	shortClient, err := NewGitClientWithBaseURL(stub.server.URL, 50*time.Millisecond)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL short timeout: %v", err)
	}
	start := time.Now()
	res = shortClient.Sync(context.Background(), GitSyncRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
		ActiveCommit: active.commit,
	})
	elapsed := time.Since(start)
	if res.Status != GitSyncUpstreamError || res.Err == nil || res.Err.Code != GitErrCodeUpstream || res.Err.HTTPStatus != http.StatusBadGateway {
		t.Fatalf("timeout must map to upstream-error 502, got %+v", res)
	}
	if elapsed > 2*time.Second {
		t.Fatalf("timeout took too long: %v", elapsed)
	}
	if active.commit != testGitCommitC2 {
		t.Fatalf("simulated active changed on timeout: %+v", active)
	}
}

func TestGitSSRFAndRepoValidation(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "sentinel-token-ssrf")
	stub := newStubGitHub(t, "sentinel-token-ssrf")
	validFiles := loadMinimalFixture(t)
	stub.addCommit(testGitCommitC1, validFiles)
	stub.setRef("main", testGitCommitC1)

	client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL: %v", err)
	}

	invalidRepos := []string{
		"",
		"https://github.com/acme/demo",
		"git@github.com:acme/demo",
		"github.com:acme",
		"github.com:acme/demo/extra",
		"github.com:acme/..",
		"github.com:../..",
		"github.com:acme/.",
		"github.com:.acme/demo",
		"github.com:acme/demo.",
		"github.com:acme/demo?x=1",
		"github.com:acme/demo#frag",
		"github.com:ac me/demo",
		"github.com:acme/demo\\x",
		"evil.com:acme/demo",
		"github.com.evil.com:acme/demo",
		"127.0.0.1:acme/demo",
		"github.com:acme//demo",
		"github.com:/acme/demo",
		"gitlab.com:acme/demo",
	}
	for _, bad := range invalidRepos {
		if err := ValidateGitRepo(bad); err == nil {
			t.Fatalf("ValidateGitRepo(%q) accepted invalid repo", bad)
		}
		before := stub.requestCount()
		_, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: bad,
			GitRef:       "main",
		})
		mustGitError(t, err, GitErrCodeRepoInvalid, http.StatusUnprocessableEntity)
		if stub.requestCount() != before {
			t.Fatalf("invalid repo %q must be rejected before upstream", bad)
		}
	}
	for _, good := range []string{"github.com:acme/demo", "github.com:A-B_1/re.po-name", "github.com:a/b"} {
		if err := ValidateGitRepo(good); err != nil {
			t.Fatalf("ValidateGitRepo(%q) rejected valid repo: %v", good, err)
		}
	}
	// Cross-host request repo is refused as a mismatch (F2).
	before := stub.requestCount()
	_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: "github.com:acme/allowed",
		Repo:         "github.com:acme/secret",
		GitRef:       "main",
	})
	mustGitError(t, err, GitErrCodeRepoMismatch, http.StatusUnprocessableEntity)
	if stub.requestCount() != before {
		t.Fatalf("repo mismatch must not call upstream")
	}

	// Cross-host redirect must be blocked without forwarding token or request.
	var evilMu sync.Mutex
	evilHits := 0
	var evilAuth []string
	evil := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilMu.Lock()
		evilHits++
		evilAuth = append(evilAuth, r.Header.Get("Authorization"))
		evilMu.Unlock()
		stubWriteJSON(w, http.StatusOK, map[string]string{"sha": testGitCommitC1, "status": "behind"})
	}))
	defer evil.Close()
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, evil.URL+"/steal", http.StatusFound)
	}))
	defer redirector.Close()
	redirectClient, err := NewGitClientWithBaseURL(redirector.URL, 2*time.Second)
	if err != nil {
		t.Fatalf("NewGitClientWithBaseURL redirector: %v", err)
	}
	_, err = redirectClient.ValidateGit(context.Background(), GitDefinitionRequest{
		ExpectedRepo: testGitRepo,
		GitRef:       "main",
	})
	ge := mustGitError(t, err, GitErrCodeUpstream, http.StatusBadGateway)
	if !strings.Contains(ge.Message, "redirect") {
		t.Fatalf("expected redirect message, got %q", ge.Message)
	}
	evilMu.Lock()
	hits := evilHits
	auths := append([]string(nil), evilAuth...)
	evilMu.Unlock()
	if hits != 0 || len(auths) != 0 {
		t.Fatalf("cross-host redirect reached evil host: hits=%d auth=%v", hits, auths)
	}
	if strings.Contains(err.Error(), "sentinel-token-ssrf") {
		t.Fatalf("token leaked in redirect error: %v", err)
	}

	// Plain http base URLs are only allowed for loopback test servers.
	if _, err := NewGitClientWithBaseURL("http://example.com", time.Second); err == nil {
		t.Fatalf("non-loopback http base URL must be rejected")
	}
	if _, err := NewGitClientWithBaseURL("ftp://example.com", time.Second); err == nil {
		t.Fatalf("non-http(s) base URL must be rejected")
	}
	if _, err := NewGitClientWithBaseURL("https://user:pass@api.github.com", time.Second); err == nil {
		t.Fatalf("base URL with userinfo must be rejected")
	}
	if _, err := NewGitClientWithBaseURL("http://127.0.0.1:12345", time.Second); err != nil {
		t.Fatalf("loopback http base URL should be allowed for tests: %v", err)
	}
}

func TestGitTreeSafetyAndCaps(t *testing.T) {
	t.Setenv(GitHubTokenEnv, "")
	files := loadMinimalFixture(t)

	t.Run("truncated tree rejected", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		entries, blobs := stubEntries(files)
		stub.addRawCommit(testGitCommitC1, entries, blobs, true)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
		})
		mustGitError(t, err, GitErrCodeTreeInvalid, http.StatusUnprocessableEntity)
		if len(stub.blobRequestsSnapshot()) != 0 {
			t.Fatalf("truncated tree must not fetch blobs")
		}
	})

	t.Run("symlink submodule unsafe path utf8 size and duplicates", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		entries, blobs := stubEntries(files)

		symlinkSHA := stubBlobID([]byte("outside-secret"))
		entries = append(entries, gitTreeEntry{Path: "workers/link", Mode: "120000", Type: "blob", SHA: symlinkSHA, Size: 14})
		entries = append(entries, gitTreeEntry{Path: "vendor/mod", Mode: "160000", Type: "commit", SHA: strings.Repeat("c", 40)})

		unsafeSHA := stubBlobID([]byte("escape"))
		entries = append(entries, gitTreeEntry{Path: "../escape.yaml", Mode: "100644", Type: "blob", SHA: unsafeSHA, Size: 6})

		badUTF8 := []byte{0xff, 0xfe}
		badID := stubBlobID(badUTF8)
		blobs[badID] = badUTF8
		entries = append(entries, gitTreeEntry{Path: "notes/bad.txt", Mode: "100644", Type: "blob", SHA: badID, Size: 2})

		hugeSHA := stubBlobID([]byte("huge"))
		entries = append(entries, gitTreeEntry{Path: "huge.bin", Mode: "100644", Type: "blob", SHA: hugeSHA, Size: DefaultMaxFileBytes + 1})

		dupData := []byte("duplicate content")
		dupID := stubBlobID(dupData)
		blobs[dupID] = dupData
		entries = append(entries, gitTreeEntry{Path: "dup.txt", Mode: "100644", Type: "blob", SHA: dupID, Size: int64(len(dupData))})
		entries = append(entries, gitTreeEntry{Path: "dup.txt", Mode: "100644", Type: "blob", SHA: dupID, Size: int64(len(dupData))})

		stub.addRawCommit(testGitCommitC1, entries, blobs, false)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		def, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
		})
		if err != nil {
			t.Fatalf("tree safety diagnostics should be returned as validation failure, got err: %v", err)
		}
		if def.Result == nil || def.Result.OK {
			t.Fatalf("expected invalid definition, got %+v", def.Result)
		}
		for _, code := range []string{ErrTreeSymlink, ErrTreePathUnsafe, ErrFileNotUTF8, ErrTreeTooLarge} {
			if !diagnosticsContain(def.Diagnostics, code, "") {
				t.Fatalf("missing diagnostic %s in %+v", code, def.Diagnostics)
			}
		}
		blobReqs := stub.blobRequestsSnapshot()
		for _, forbidden := range []string{symlinkSHA, unsafeSHA, hugeSHA} {
			for _, got := range blobReqs {
				if got == forbidden {
					t.Fatalf("forbidden/oversized entry blob %s was fetched", forbidden)
				}
			}
		}
		for _, f := range def.Files {
			switch f.Path {
			case "workers/link", "vendor/mod", "../escape.yaml", "notes/bad.txt", "huge.bin":
				t.Fatalf("unsafe file %q leaked into Files", f.Path)
			}
		}
	})

	t.Run("max files cap", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		stub.addCommit(testGitCommitC1, files)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		client.maxFiles = 1
		def, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if def.Result.OK || !diagnosticsContain(def.Diagnostics, ErrTreeTooLarge, "") {
			t.Fatalf("expected E0104 max files failure, got %+v", def.Diagnostics)
		}
		if len(stub.blobRequestsSnapshot()) != 0 {
			t.Fatalf("max files cap must skip blob fetches")
		}
	})

	t.Run("tree bytes cap", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		stub.addCommit(testGitCommitC1, files)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		def, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
			Options:      Options{MaxTreeBytes: 32},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if def.Result.OK || !diagnosticsContain(def.Diagnostics, ErrTreeTooLarge, "") {
			t.Fatalf("expected E0104 tree byte cap failure, got %+v", def.Diagnostics)
		}
		if len(stub.blobRequestsSnapshot()) != 0 {
			t.Fatalf("tree byte cap must skip blob fetches")
		}
	})

	t.Run("per-file cap and decoded blob cap", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		stub.addCommit(testGitCommitC1, files)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		def, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
			Options:      Options{MaxFileBytes: 10},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if def.Result.OK || !diagnosticsContain(def.Diagnostics, ErrTreeTooLarge, "") {
			t.Fatalf("expected E0104 per-file cap failure, got %+v", def.Diagnostics)
		}

		// A blob that lies about its size in the tree must still be capped after decode.
		stub2 := newStubGitHub(t, "")
		bigData := []byte(strings.Repeat("A", 50))
		id := stubBlobID(bigData)
		entries := []gitTreeEntry{{Path: "factory.yaml", Mode: "100644", Type: "blob", SHA: id, Size: 2}}
		stub2.addRawCommit(testGitCommitC1, entries, map[string][]byte{id: bigData}, false)
		stub2.setRef("main", testGitCommitC1)
		client2, err := NewGitClientWithBaseURL(stub2.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		def2, err := client2.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
			Commit:       testGitCommitC1,
			Options:      Options{MaxFileBytes: 10},
		})
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if def2.Result.OK || !diagnosticsContain(def2.Diagnostics, ErrTreeTooLarge, "factory.yaml") {
			t.Fatalf("expected decoded-size E0104, got %+v", def2.Diagnostics)
		}
		if len(stub2.blobRequestsSnapshot()) != 1 {
			t.Fatalf("expected one blob fetch before decoded cap check, got %v", stub2.blobRequestsSnapshot())
		}
	})

	t.Run("git_path traversal rejected before upstream", func(t *testing.T) {
		stub := newStubGitHub(t, "")
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		for _, bad := range []string{"../x", "/abs", "a/../b", "a\\b", "a//b", "C:/x"} {
			_, err := client.ValidateGit(context.Background(), GitDefinitionRequest{
				ExpectedRepo: testGitRepo,
				GitRef:       "main",
				Commit:       testGitCommitC1,
				GitPath:      bad,
			})
			mustGitError(t, err, GitErrCodePathInvalid, http.StatusUnprocessableEntity)
		}
		if stub.requestCount() != 0 {
			t.Fatalf("invalid git_path must not call upstream")
		}
	})

	t.Run("upstream response size cap", func(t *testing.T) {
		big := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"sha":"` + strings.Repeat("a", 400) + `"}`))
		}))
		defer big.Close()
		client, err := NewGitClientWithBaseURL(big.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		client.maxResponseBytes = 128
		_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
		})
		mustGitError(t, err, GitErrCodeUpstream, http.StatusBadGateway)
	})
}

func TestGitTokenOnlyFromEnv(t *testing.T) {
	const envToken = "env-only-sentinel-token"

	t.Run("uses env token and never request field", func(t *testing.T) {
		t.Setenv(GitHubTokenEnv, envToken)
		stub := newStubGitHub(t, envToken)
		files := loadMinimalFixture(t)
		stub.addCommit(testGitCommitC1, files)
		stub.setRef("main", testGitCommitC1)

		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		var req GitDefinitionRequest
		payload := `{"ExpectedRepo":"github.com:acme/demo","GitRef":"main","token":"request-token-must-be-ignored","github_token":"request-token-must-be-ignored"}`
		if err := json.Unmarshal([]byte(payload), &req); err != nil {
			t.Fatalf("unmarshal request: %v", err)
		}
		def, err := client.ValidateGit(context.Background(), req)
		if err != nil {
			t.Fatalf("ValidateGit: %v", err)
		}
		if def.Result == nil || !def.Result.OK {
			t.Fatalf("expected valid definition")
		}
		auths := stub.authSnapshot()
		if len(auths) == 0 {
			t.Fatalf("expected upstream requests")
		}
		for _, a := range auths {
			if a != "Bearer "+envToken {
				t.Fatalf("unexpected Authorization header: %q", a)
			}
			if strings.Contains(a, "request-token-must-be-ignored") {
				t.Fatalf("token from request payload was used")
			}
		}
		blob, _ := json.Marshal(def)
		if strings.Contains(string(blob), envToken) {
			t.Fatalf("token leaked into definition payload")
		}
	})

	t.Run("no env token means unauthenticated", func(t *testing.T) {
		t.Setenv(GitHubTokenEnv, "")
		stub := newStubGitHub(t, "")
		files := loadMinimalFixture(t)
		stub.addCommit(testGitCommitC1, files)
		stub.setRef("main", testGitCommitC1)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
		})
		if err != nil {
			t.Fatalf("ValidateGit without token: %v", err)
		}
		for _, a := range stub.authSnapshot() {
			if a != "" {
				t.Fatalf("expected no Authorization header, got %q", a)
			}
		}
	})

	t.Run("errors do not echo token or upstream body", func(t *testing.T) {
		t.Setenv(GitHubTokenEnv, envToken)
		stub := newStubGitHub(t, envToken)
		stub.setCommitStatus(http.StatusInternalServerError)
		client, err := NewGitClientWithBaseURL(stub.server.URL, 2*time.Second)
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ValidateGit(context.Background(), GitDefinitionRequest{
			ExpectedRepo: testGitRepo,
			GitRef:       "main",
		})
		ge := mustGitError(t, err, GitErrCodeUpstream, http.StatusBadGateway)
		if strings.Contains(ge.Message, envToken) || strings.Contains(ge.Message, "upstream failure") {
			t.Fatalf("error leaked token or upstream body: %q", ge.Message)
		}
	})
}

func TestGitValidationHelpers(t *testing.T) {
	validRefs := []string{"main", "release/v1.0.0", "feature/x_y-z", "refs/heads/main"}
	for _, ref := range validRefs {
		if err := ValidateGitRef(ref); err != nil {
			t.Fatalf("ValidateGitRef(%q) rejected valid ref: %v", ref, err)
		}
	}
	invalidRefs := []string{"", "a..b", "/main", "main/", "a//b", "a@{1}", "a b", "a~b", "a^b", "a:b", "a?b", "-main", ".hidden", "a/.hidden", "a/.", "main.lock", "a.lock/b", "main."}
	for _, ref := range invalidRefs {
		if err := ValidateGitRef(ref); err == nil {
			t.Fatalf("ValidateGitRef(%q) accepted invalid ref", ref)
		}
	}

	validPaths := []string{"", "factories/demo", "a/b/c.yaml"}
	for _, p := range validPaths {
		if err := ValidateGitPath(p); err != nil {
			t.Fatalf("ValidateGitPath(%q) rejected valid path: %v", p, err)
		}
	}
	invalidPaths := []string{"/abs", "../x", "a/../b", "a/./b", "a//b", "a\\b", "C:/x", "a:b", "a\x00b"}
	for _, p := range invalidPaths {
		if err := ValidateGitPath(p); err == nil {
			t.Fatalf("ValidateGitPath(%q) accepted invalid path", p)
		}
	}

	if err := ValidateGitCommit(testGitCommitC1); err != nil {
		t.Fatalf("valid commit rejected: %v", err)
	}
	for _, bad := range []string{"", strings.ToUpper(testGitCommitHex), testGitCommitHex[:39], testGitCommitHex + "0", "g" + testGitCommitHex[1:]} {
		if err := ValidateGitCommit(bad); err == nil {
			t.Fatalf("ValidateGitCommit(%q) accepted invalid commit", bad)
		}
	}

	// Default client is pinned to api.github.com with a 10s timeout.
	c := NewGitClient()
	if c.timeout != 10*time.Second || c.httpClient.Timeout != 10*time.Second {
		t.Fatalf("default timeout = %v / %v, want 10s", c.timeout, c.httpClient.Timeout)
	}
	if c.baseRaw != "https://api.github.com" {
		t.Fatalf("default base = %q, want https://api.github.com", c.baseRaw)
	}

	// errors.As / GitErrorOf round trip.
	err := &GitError{Code: GitErrCodeUpstream, Message: "x", HTTPStatus: 502}
	wrapped := errors.New("outer")
	if ge, ok := GitErrorOf(wrapped); ok || ge != nil {
		t.Fatalf("non-GitError must not be extracted")
	}
	if ge, ok := GitErrorOf(err); !ok || ge.Code != GitErrCodeUpstream {
		t.Fatalf("GitErrorOf failed for direct error")
	}
}
