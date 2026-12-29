// Package publish turns the verified change of a work item into a draft pull
// request, and follows that pull request until a person merges or closes it.
//
// The change comes from the node that verified it. The gateway checks it once
// more, and is the only one that holds a GitHub token. Nothing here merges.
package publish

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha1" //nolint:gosec // the object format of git
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/nats-io/nats.go"

	"github.com/aegis/aegis/internal/factory/integration/github"
)

const (
	maxFiles       = 200
	maxBytes       = 5 << 20
	maxUnpacked    = 16 << 20 // base64 and names included
	fetchPartLimit = 64
)

// refusal is a change that will never be published as it is.
type refusal struct{ why string }

func (e refusal) Error() string { return e.why }

// IsRefusal reports whether asking again would give the same answer.
func IsRefusal(err error) bool {
	var r refusal
	return errors.As(err, &r)
}

func refuse(format string, args ...any) error { return refusal{fmt.Sprintf(format, args...)} }

// File is one changed file. Content is nil for a deleted one.
type File struct {
	Path    string `json:"path"`
	Mode    string `json:"mode"`
	SHA     string `json:"sha"`
	Added   bool   `json:"added"`
	Deleted bool   `json:"deleted"`
	Content []byte `json:"content"`
}

// Change is the verified commit of a node, as a list of files.
type Change struct {
	Base   string `json:"base"`
	Commit string `json:"commit"`
	Tree   string `json:"tree"`
	Files  []File `json:"files"`
}

// blobSHA is the name git gives to a file with this content.
func blobSHA(content []byte) string {
	h := sha1.New() //nolint:gosec // the object format of git
	fmt.Fprintf(h, "blob %d\x00", len(content))
	h.Write(content)
	return hex.EncodeToString(h.Sum(nil))
}

func safePath(p string) bool {
	if p == "" || len(p) > 1024 || !utf8.ValidString(p) || strings.ContainsAny(p, "\\\x00\n\r") {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "" || part == "." || part == ".." || strings.EqualFold(part, ".git") {
			return false
		}
	}
	return true
}

// globToRegexp follows globToRegExp in node-daemon/executors/verify_commands.mjs.
func globToRegexp(pattern string) *regexp.Regexp {
	p := strings.ReplaceAll(strings.TrimSpace(pattern), `\`, "/")
	if p == "" || strings.HasPrefix(p, "/") {
		return nil
	}
	var b strings.Builder
	b.WriteString("^")
	for i := 0; i < len(p); i++ {
		switch {
		case strings.HasPrefix(p[i:], "**/"):
			b.WriteString("(?:.*/)?")
			i += 2
		case strings.HasPrefix(p[i:], "**"):
			b.WriteString(".*")
			i++
		case p[i] == '*':
			b.WriteString("[^/]*")
		case p[i] == '?':
			b.WriteString("[^/]")
		default:
			b.WriteString(regexp.QuoteMeta(string(p[i])))
		}
	}
	re, err := regexp.Compile(b.String() + "$")
	if err != nil {
		return nil
	}
	return re
}

// checkChange decides again what the node already decided, on the exact files
// that are about to be published.
func checkChange(c Change, row Row) error {
	if c.Base != row.BaseSHA || c.Commit != row.CommitSHA || c.Tree != row.TreeSHA {
		return refuse("the node sent another change than the one that was verified")
	}
	if len(c.Files) == 0 || len(c.Files) > maxFiles {
		return refuse("the change has %d files; 1 to %d are allowed", len(c.Files), maxFiles)
	}
	var forbidden []*regexp.Regexp
	for _, p := range row.Forbidden {
		re := globToRegexp(p)
		if re == nil {
			return refuse("invalid forbidden path pattern %q", p)
		}
		forbidden = append(forbidden, re)
	}
	for _, f := range c.Files {
		for i, re := range forbidden {
			if re.MatchString(f.Path) {
				return refuse("%s is protected by %q", f.Path, row.Forbidden[i])
			}
		}
	}
	return checkFiles(c.Files)
}

// checkFiles accepts ordinary files with safe names, within the limits.
func checkFiles(files []File) error {
	if len(files) > maxFiles {
		return refuse("the change has %d files; %d are allowed", len(files), maxFiles)
	}
	size := 0
	for _, f := range files {
		if !safePath(f.Path) {
			return refuse("invalid path %q", f.Path)
		}
		if f.Deleted {
			continue
		}
		if f.Mode != "100644" && f.Mode != "100755" {
			return refuse("%s has the mode %s; only ordinary files can be published", f.Path, f.Mode)
		}
		if blobSHA(f.Content) != f.SHA {
			return refuse("the content of %s does not match its hash", f.Path)
		}
		if size += len(f.Content); size > maxBytes {
			return refuse("the change is larger than %d bytes", maxBytes)
		}
	}
	return nil
}

// Fetcher gets a verified change from the node that holds it.
type Fetcher interface {
	Fetch(ctx context.Context, nodeID string, row Row) (Change, error)
}

// NATSFetcher asks the node over NATS (node-daemon/change_export.mjs).
type NATSFetcher struct{ Conn *nats.Conn }

func (f NATSFetcher) Fetch(ctx context.Context, nodeID string, row Row) (Change, error) {
	packed, err := f.fetch(ctx, nodeID, row, false)
	if err != nil {
		return Change{}, err
	}
	return unpack(packed)
}

// Checkpoint gets the state of a work item after a stage: the archive as the
// node made it, and what is in it. The caller checks it with CheckCheckpoint.
func (f NATSFetcher) Checkpoint(ctx context.Context, nodeID string, row Row) ([]byte, Change, error) {
	packed, err := f.fetch(ctx, nodeID, row, true)
	if err != nil {
		return nil, Change{}, err
	}
	c, err := unpack(packed)
	return packed, c, err
}

func (f NATSFetcher) fetch(ctx context.Context, nodeID string, row Row, checkpoint bool) ([]byte, error) {
	if f.Conn == nil {
		return nil, errors.New("no NATS connection")
	}
	if nodeID == "" || strings.ContainsAny(nodeID, ".*> \t\r\n") {
		return nil, refuse("the node of run %s is unknown", row.RunID)
	}
	var packed []byte
	for range fetchPartLimit {
		req, err := json.Marshal(map[string]any{
			"work_item_id": row.WorkItemID, "repository": row.Repo, "commit": row.CommitSHA, "offset": len(packed), "checkpoint": checkpoint,
		})
		if err != nil {
			return nil, err
		}
		cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
		msg, err := f.Conn.RequestWithContext(cctx, "aegis.v1.node."+nodeID+".change", req)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("node %s did not hand over the change: %w", nodeID, err)
		}
		var part struct {
			Error  string `json:"error"`
			Size   int    `json:"size"`
			SHA256 string `json:"sha256"`
			Data   []byte `json:"data"`
		}
		if err := json.Unmarshal(msg.Data, &part); err != nil {
			return nil, err
		}
		if part.Error != "" {
			return nil, refuse("node %s: %s", nodeID, part.Error)
		}
		if part.Size > maxUnpacked || len(part.Data) == 0 {
			return nil, refuse("node %s sent an invalid change", nodeID)
		}
		if packed = append(packed, part.Data...); len(packed) < part.Size {
			continue
		}
		if sum := sha256.Sum256(packed); hex.EncodeToString(sum[:]) != part.SHA256 {
			return nil, errors.New("the change was damaged on the way")
		}
		return packed, nil
	}
	return nil, refuse("the change has too many parts")
}

func unpack(packed []byte) (Change, error) {
	zr, err := gzip.NewReader(bytes.NewReader(packed))
	if err != nil {
		return Change{}, err
	}
	raw, err := io.ReadAll(io.LimitReader(zr, maxUnpacked+1))
	if err != nil {
		return Change{}, err
	}
	if len(raw) > maxUnpacked {
		return Change{}, refuse("the change is too large")
	}
	var c Change
	return c, json.Unmarshal(raw, &c)
}

// CheckCheckpoint decides whether a checkpoint may be stored: it is of the
// commit that the node named, holds only ordinary files, and no credential that
// was not in the repository before. github may be nil; a file that was changed
// and looks as if it had one is then refused.
func CheckCheckpoint(ctx context.Context, gh *github.Client, c Change, row Row) error {
	if c.Base != row.BaseSHA || c.Commit != row.CommitSHA || c.Tree != row.TreeSHA {
		return refuse("the node sent another commit than the one it named")
	}
	if err := checkFiles(c.Files); err != nil {
		return err
	}
	return checkSecrets(ctx, gh, c, row)
}

// StoredFirst publishes from the checkpoint that the gateway keeps, so that the
// node may be gone. Stored returns nil when there is none.
type StoredFirst struct {
	Stored func(ctx context.Context, row Row) ([]byte, error)
	// Holds says whether the node still holds the work item. A node that the item
	// moved away from is not asked.
	Holds func(ctx context.Context, workItemID, nodeID string) (bool, error)
	Node  Fetcher
}

func (f StoredFirst) Fetch(ctx context.Context, nodeID string, row Row) (Change, error) {
	packed, err := f.Stored(ctx, row)
	if err != nil {
		return Change{}, err
	}
	if packed != nil {
		return unpack(packed)
	}
	if holds, err := f.Holds(ctx, row.WorkItemID, nodeID); err != nil {
		return Change{}, err
	} else if !holds {
		return Change{}, refuse("the work item has moved away from node %s, and no checkpoint has the change", nodeID)
	}
	return f.Node.Fetch(ctx, nodeID, row)
}
