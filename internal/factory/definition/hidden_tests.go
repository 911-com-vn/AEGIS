package definition

import (
	"path"
	"strings"
)

// HiddenTests decide whether a benchmark task was solved. They are taken from
// the commit that solved it once, and the agent never sees them.
type HiddenTests struct {
	Ref     string   // commit that has the tests
	Paths   []string // the test files
	Command string   // passes when the task is solved
}

// ParseHiddenTests reads x-aegis.hiddenTests of a benchmark task. It returns nil
// if there are none, or if they are not usable.
func ParseHiddenTests(xaegis map[string]any) *HiddenTests {
	m, _ := xaegis["hiddenTests"].(map[string]any)
	h := HiddenTests{}
	h.Ref, _ = m["ref"].(string)
	h.Command, _ = m["command"].(string)
	raw, _ := m["paths"].([]any)
	for _, v := range raw {
		p, _ := v.(string)
		if p == "" || strings.HasPrefix(p, "/") || strings.Contains(p, "\\") || path.Clean(p) != p || strings.HasPrefix(p, "..") {
			return nil
		}
		h.Paths = append(h.Paths, p)
	}
	if len(m) != 3 || !sha40Re.MatchString(h.Ref) || strings.TrimSpace(h.Command) == "" || len(h.Command) > 512 || len(h.Paths) == 0 || len(h.Paths) > 20 {
		return nil
	}
	return &h
}
