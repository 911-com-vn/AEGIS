package definition

import (
	"archive/zip"
	"bytes"
	"errors"
	"io"
	"path"
	"regexp"
	"sort"
	"strings"
)

var (
	ErrZipPathTraversal = errors.New("zip_path_traversal")
	exportSecretPatterns = []*regexp.Regexp{
		regexp.MustCompile(`sk-[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`ghp_[A-Za-z0-9]{20,}`),
		regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`),
		regexp.MustCompile(`xox[baprs]-[A-Za-z0-9-]{10,}`),
		regexp.MustCompile(`AKIA[0-9A-Z]{16}`),
	}
)

// ScrubSecretsForExport replaces common secret tokens with a safe placeholder
// before writing files into a portable Factory .zip bundle (#13).
func ScrubSecretsForExport(content string) (string, int) {
	scrubbed := content
	count := 0
	for _, re := range exportSecretPatterns {
		matches := re.FindAllString(scrubbed, -1)
		if len(matches) > 0 {
			count += len(matches)
			scrubbed = re.ReplaceAllLiteralString(scrubbed, "${AEGIS_REDACTED_SECRET}")
		}
	}
	return scrubbed, count
}

// ExportBundleZip packages a map of relative paths -> file contents into a
// deterministic, secret-scrubbed .zip archive (#13).
func ExportBundleZip(files map[string]string) ([]byte, int, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	keys := make([]string, 0, len(files))
	for k := range files {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	totalScrubbed := 0
	for _, k := range keys {
		clean := path.Clean(strings.TrimPrefix(strings.ReplaceAll(k, "\\", "/"), "/"))
		if clean == "." || strings.HasPrefix(clean, "../") {
			_ = zw.Close()
			return nil, 0, ErrZipPathTraversal
		}
		w, err := zw.Create(clean)
		if err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
		safe, n := ScrubSecretsForExport(files[k])
		totalScrubbed += n
		if _, err := io.WriteString(w, safe); err != nil {
			_ = zw.Close()
			return nil, 0, err
		}
	}
	if err := zw.Close(); err != nil {
		return nil, 0, err
	}
	return buf.Bytes(), totalScrubbed, nil
}

// ImportBundleZip safely extracts files from a portable Factory .zip bundle,
// rejecting zip-slip path traversal and resolving name collisions (#13).
func ImportBundleZip(data []byte, existingAlias string, collisionMode string) (map[string]string, string, error) {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, "", err
	}
	out := make(map[string]string, len(zr.File))
	for _, f := range zr.File {
		if f.FileInfo().IsDir() {
			continue
		}
		clean := path.Clean(strings.TrimPrefix(strings.ReplaceAll(f.Name, "\\", "/"), "/"))
		if clean == "." || strings.HasPrefix(clean, "../") || strings.Contains(clean, "/../") {
			return nil, "", ErrZipPathTraversal
		}
		rc, err := f.Open()
		if err != nil {
			return nil, "", err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 2<<20))
		_ = rc.Close()
		if err != nil {
			return nil, "", err
		}
		out[clean] = string(b)
	}
	resolvedAlias := existingAlias
	if existingAlias != "" && strings.EqualFold(strings.TrimSpace(collisionMode), "rename") {
		resolvedAlias = existingAlias + "-imported"
	}
	return out, resolvedAlias, nil
}
