package selfimprove

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/aegis/aegis/internal/factory/definition"
)

var hunkHeader = regexp.MustCompile(`^@@ -(\d+)(?:,\d+)? \+\d+(?:,\d+)? @@`)

// ApplyDiff applies a unified diff to the files of a definition. The line
// numbers that a model writes are often wrong, so a hunk goes where its old
// lines are found; if that is nowhere, or not clear, the diff is refused.
func ApplyDiff(files []definition.File, diff string) ([]definition.File, error) {
	content := map[string]string{}
	original := map[string]definition.File{}
	for _, f := range files {
		content[f.Path], original[f.Path] = f.Content, f
	}
	name := func(header string) string {
		header, _, _ = strings.Cut(strings.TrimSpace(header[4:]), "\t")
		return strings.TrimPrefix(strings.TrimPrefix(header, "a/"), "b/")
	}
	lines := strings.Split(strings.ReplaceAll(diff, "\r\n", "\n"), "\n")
	changed := 0
	for i := 0; i < len(lines); {
		if !strings.HasPrefix(lines[i], "--- ") || i+1 >= len(lines) || !strings.HasPrefix(lines[i+1], "+++ ") {
			i++
			continue
		}
		from, to := name(lines[i]), name(lines[i+1])
		i += 2
		target := to
		if to == "/dev/null" {
			target = from
		}
		if _, err := normalizeCandidatePath(target); err != nil {
			return nil, err
		}
		if from != "/dev/null" && to != "/dev/null" && from != to {
			return nil, fmt.Errorf("%s: a diff cannot rename files", from)
		}
		old, exists := content[target]
		if exists == (from == "/dev/null") {
			return nil, fmt.Errorf("%s: the file is there or not there, against what the diff says", target)
		}
		var text []string
		if exists {
			text = strings.Split(old, "\n")
		}
		at := 0
		for i < len(lines) && strings.HasPrefix(lines[i], "@@") {
			hint := -1
			if m := hunkHeader.FindStringSubmatch(lines[i]); m != nil {
				_, _ = fmt.Sscan(m[1], &hint)
				hint--
			}
			i++
			var before, after []string
			for ; i < len(lines) && !strings.HasPrefix(lines[i], "@@"); i++ {
				l := lines[i]
				if strings.HasPrefix(l, "--- ") && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "+++ ") {
					break
				}
				switch {
				case l == "":
					if i == len(lines)-1 {
						continue // the end of the text, not an empty line
					}
					before, after = append(before, ""), append(after, "")
				case l[0] == ' ':
					before, after = append(before, l[1:]), append(after, l[1:])
				case l[0] == '-':
					before = append(before, l[1:])
				case l[0] == '+':
					after = append(after, l[1:])
				case l[0] == '\\':
				default:
					return nil, fmt.Errorf("%s: unexpected line %q in the diff", target, l)
				}
			}
			pos, err := locate(text, before, at, hint)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", target, err)
			}
			text = slices.Concat(text[:pos], after, text[pos+len(before):])
			at = pos + len(after)
			changed++
		}
		if to == "/dev/null" {
			delete(content, target)
			changed++
			continue
		}
		result := strings.Join(text, "\n")
		if !exists && !strings.HasSuffix(result, "\n") {
			result += "\n"
		}
		content[target] = result
	}
	if changed == 0 {
		return nil, errors.New("the diff changes nothing")
	}
	paths := make([]string, 0, len(content))
	for p := range content {
		paths = append(paths, p)
	}
	slices.Sort(paths)
	out := make([]definition.File, 0, len(paths))
	for _, p := range paths {
		f := original[p]
		if f.Path == "" || f.Content != content[p] {
			sum := sha256.Sum256([]byte(content[p]))
			f.Path, f.Content, f.SHA256 = p, content[p], hex.EncodeToString(sum[:])
			if f.MediaType == "" {
				f.MediaType = "text/markdown"
			}
		}
		out = append(out, f)
	}
	return out, nil
}

// locate finds old lines in a text, not before a position.
func locate(text, old []string, from, hint int) (int, error) {
	if len(old) == 0 {
		if len(text) == 0 {
			return 0, nil
		}
		if hint+1 >= from && hint+1 <= len(text) && hint >= 0 {
			return hint + 1, nil // "@@ -n,0": after line n
		}
		return 0, errors.New("a hunk without context has no place")
	}
	var found []int
	for p := from; p+len(old) <= len(text); p++ {
		if slices.Equal(text[p:p+len(old)], old) {
			found = append(found, p)
		}
	}
	switch {
	case len(found) == 1 || slices.Contains(found, hint):
		if slices.Contains(found, hint) {
			return hint, nil
		}
		return found[0], nil
	case len(found) == 0:
		return 0, errors.New("the lines that the diff wants to change are not there")
	}
	return 0, errors.New("the lines that the diff wants to change are there more than once")
}
