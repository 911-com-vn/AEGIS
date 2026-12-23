package artifact

import (
	"bytes"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/aegis/aegis/internal/redact"
)

// MaxBytes returns the configured artifact size cap (AEGIS_ARTIFACT_MAX_BYTES).
func MaxBytes() int64 {
	if raw := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_MAX_BYTES")); raw != "" {
		if n, err := strconv.ParseInt(raw, 10, 64); err == nil && n > 0 {
			return n
		}
	}
	return DefaultMaxBytes
}

var kindMIMEAllowlist = map[string]map[string]bool{
	KindPlan:       {"text/markdown": true, "text/plain": true},
	KindReport:     {"text/markdown": true, "text/plain": true, "application/pdf": true},
	KindScreenshot: {"image/png": true, "image/jpeg": true, "image/webp": true},
	KindRecording:  {"video/mp4": true, "video/webm": true},
}

var dangerousMIME = map[string]bool{
	"text/html": true, "image/svg+xml": true,
	"application/javascript": true, "text/javascript": true,
	"application/x-sh": true, "application/xhtml+xml": true,
}

// SniffMIME determines MIME from magic bytes / UTF-8 text, never from a client
// header (R18). Returns "" for unknown or dangerous content.
func SniffMIME(data []byte) string {
	if len(data) == 0 {
		return "text/plain"
	}
	switch {
	case bytes.HasPrefix(data, []byte("\x89PNG\r\n\x1a\n")):
		return "image/png"
	case bytes.HasPrefix(data, []byte("\xff\xd8\xff")):
		return "image/jpeg"
	case len(data) >= 12 && bytes.Equal(data[:4], []byte("RIFF")) && bytes.Equal(data[8:12], []byte("WEBP")):
		return "image/webp"
	case len(data) >= 8 && bytes.Equal(data[4:8], []byte("ftyp")):
		return "video/mp4"
	case bytes.HasPrefix(data, []byte("\x1a\x45\xdf\xa3")):
		return "video/webm"
	case bytes.HasPrefix(data, []byte("%PDF-")):
		return "application/pdf"
	}
	if !utf8.Valid(data) {
		return ""
	}
	lower := strings.ToLower(string(data))
	for _, bad := range []string{"<script", "<!doctype html", "<html", "<svg", "javascript:", "<?xml"} {
		if strings.Contains(lower, bad) {
			return ""
		}
	}
	for _, b := range data {
		if b < 0x20 && b != '\t' && b != '\n' && b != '\r' {
			return ""
		}
	}
	if strings.HasPrefix(lower, "# ") || strings.Contains(lower, "\n#") || strings.Contains(lower, "\n- ") {
		return "text/markdown"
	}
	return "text/plain"
}

// Inspect validates size, MIME allowlist and returns redacted bytes + MIME.
// Text kinds pass through internal/redact (meta.redacted=true).
func Inspect(kind string, clientContentType string, data []byte) ([]byte, string, bool, error) {
	allowed, ok := kindMIMEAllowlist[kind]
	if !ok {
		return nil, "", false, ErrInvalidInput
	}
	max := MaxBytes()
	if int64(len(data)) > max {
		return nil, "", false, ErrTooLarge
	}
	if dangerousMIME[strings.ToLower(strings.TrimSpace(strings.Split(clientContentType, ";")[0]))] {
		return nil, "", false, ErrUnsupportedMediaType
	}
	if strings.HasPrefix(clientContentType, "text/") && int64(len(data)) > MaxTextBytes {
		return nil, "", false, ErrTooLarge
	}
	mime := SniffMIME(data)
	if mime == "" || !allowed[mime] {
		return nil, "", false, ErrUnsupportedMediaType
	}
	if strings.HasPrefix(mime, "text/") {
		if int64(len(data)) > MaxTextBytes {
			return nil, "", false, ErrTooLarge
		}
		redacted, count := redact.Redact(string(data))
		return []byte(redacted), mime, count > 0, nil
	}
	return data, mime, false, nil
}

const prLinkHost = "github.com"

// artifactHostAllowlist parses AEGIS_ARTIFACT_HOST_ALLOWLIST (comma-separated,
// default github.com). Entries starting with "." match a domain suffix.
func artifactHostAllowlist() []string {
	raw := strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_HOST_ALLOWLIST"))
	if raw == "" {
		raw = prLinkHost
	}
	out := []string{}
	for _, part := range strings.Split(raw, ",") {
		h := strings.ToLower(strings.TrimSpace(part))
		h = strings.TrimSuffix(h, ".")
		if h == "" || h == "*" {
			continue
		}
		out = append(out, h)
	}
	if len(out) == 0 {
		out = []string{prLinkHost}
	}
	return out
}

// allowLoopbackDev reports the explicit dev-only override for loopback
// preview URLs. Production must never set AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV.
func allowLoopbackDev() bool {
	return strings.TrimSpace(os.Getenv("AEGIS_ARTIFACT_ALLOW_LOOPBACK_DEV")) == "1"
}

func hostInAllowlist(host string, allow []string) bool {
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	for _, entry := range allow {
		if strings.HasPrefix(entry, ".") {
			base := strings.TrimPrefix(entry, ".")
			if host == base || strings.HasSuffix(host, entry) {
				return true
			}
		} else if host == entry {
			return true
		}
	}
	return false
}

func isNumericHost(host string) bool {
	if host == "" {
		return true
	}
	for _, r := range host {
		if (r < '0' || r > '9') && r != '.' && r != 'x' && r != 'X' {
			return false
		}
	}
	return true
}

// classifyHost returns (isLoopback, blocked) for a lowercase hostname/IP literal.
func classifyHost(host string) (bool, bool) {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true, true
	}
	if ip := net.ParseIP(host); ip != nil {
		if ip.IsLoopback() {
			return true, true
		}
		if ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() ||
			ip.IsMulticast() || ip.IsUnspecified() {
			return false, true
		}
		return false, false
	}
	// Reject numeric/hex-encoded host tricks (e.g. 2130706433, 0x7f000001).
	if isNumericHost(host) {
		return false, true
	}
	return false, false
}

// ValidateURL enforces the F20-F5 link policy: https:// only, host allowlist,
// no userinfo/control chars/fragments abuse, no private/loopback IPs. Loopback
// is only accepted behind the explicit dev flag.
func ValidateURL(raw string) error {
	if strings.TrimSpace(raw) == "" {
		return ErrInvalidInput
	}
	if raw != strings.TrimSpace(raw) {
		return ErrURLNotAllowed
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c == 0x7f || c == '\\' {
			return ErrURLNotAllowed
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ErrURLNotAllowed
	}
	if u.Opaque != "" || u.User != nil {
		return ErrURLNotAllowed
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "" {
		return ErrURLNotAllowed
	}
	dev := allowLoopbackDev()
	loop, blocked := classifyHost(host)
	if loop {
		if !dev {
			return ErrURLNotAllowed
		}
	} else if blocked {
		return ErrURLNotAllowed
	}
	switch scheme {
	case "https":
		if u.Port() != "" && u.Port() != "443" {
			return ErrURLNotAllowed
		}
	case "http":
		if !(dev && loop) {
			return ErrURLNotAllowed
		}
	default:
		return ErrURLNotAllowed
	}
	// Loopback under the explicit dev flag bypasses the host allowlist; every
	// other host must match the canonical allowlist.
	if !(dev && loop) && !hostInAllowlist(host, artifactHostAllowlist()) {
		return ErrURLNotAllowed
	}
	return nil
}

// PRLinkRef is the canonical parsed form of a pull-request link.
type PRLinkRef struct {
	Host         string
	Repo         string
	Number       int
	CanonicalURL string
}

func validRepoPart(s string) bool {
	if s == "" || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if !((r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.') {
			return false
		}
	}
	return true
}

// ParsePRLinkURL verifies and canonicalizes https://<host>/<owner>/<repo>/pull/<n>.
// F20-F5: repo/number attribution comes only from this canonical URL, never
// from caller-supplied meta.
func ParsePRLinkURL(raw string) (PRLinkRef, error) {
	if err := ValidateURL(raw); err != nil {
		return PRLinkRef{}, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	if strings.ToLower(u.Scheme) != "https" {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	if u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host != prLinkHost {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	path := strings.TrimSuffix(u.Path, "/")
	segs := strings.Split(strings.TrimPrefix(path, "/"), "/")
	if len(segs) != 4 || segs[2] != "pull" {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	owner, repo, numStr := segs[0], segs[1], segs[3]
	if !validRepoPart(owner) || !validRepoPart(repo) {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	n, nerr := strconv.Atoi(numStr)
	if nerr != nil || n <= 0 || strconv.Itoa(n) != numStr {
		return PRLinkRef{}, ErrURLNotAllowed
	}
	return PRLinkRef{
		Host:         host,
		Repo:         owner + "/" + repo,
		Number:       n,
		CanonicalURL: "https://" + host + "/" + owner + "/" + repo + "/pull/" + strconv.Itoa(n),
	}, nil
}

// ContentDisposition returns the §6.2 header value: inline for image/video,
// attachment otherwise (blocks active content rendering).
func ContentDisposition(mime, title string) string {
	if strings.HasPrefix(mime, "image/") || strings.HasPrefix(mime, "video/") {
		return "inline"
	}
	safe := strings.Map(func(r rune) rune {
		if r == '"' || r == '\\' || r == '\r' || r == '\n' {
			return '_'
		}
		return r
	}, title)
	if safe == "" {
		safe = "artifact"
	}
	return `attachment; filename="` + safe + `"`
}
