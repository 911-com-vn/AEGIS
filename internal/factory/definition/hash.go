package definition

import (
	"crypto/sha256"
	"encoding/hex"
	"sort"
	"strings"
)

// normalizeLF converts CRLF and CR line endings to LF.
func normalizeLF(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	return s
}

func sha256Hex(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])
}

// Hash computes the canonical SHA-256 of a factory definition file set (F15 §5).
// Format: sha256 of manifest lines "<path>\0<sha256(content-LF)>\n" sorted by path (byte order).
// Independent of read order, CRLF vs LF, absolute paths, and mtime.
func Hash(files []File) string {
	if len(files) == 0 {
		return sha256Hex("")
	}
	sorted := make([]File, len(files))
	copy(sorted, files)
	sort.Slice(sorted, func(i, j int) bool {
		return sorted[i].Path < sorted[j].Path
	})
	var b strings.Builder
	for _, f := range sorted {
		contentHash := sha256Hex(normalizeLF(f.Content))
		b.WriteString(f.Path)
		b.WriteByte(0)
		b.WriteString(contentHash)
		b.WriteByte('\n')
	}
	return sha256Hex(b.String())
}
