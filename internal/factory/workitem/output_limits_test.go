package workitem

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Long output is cut to its tail. The cut must keep the closing envelope and
// stay valid UTF-8, or Postgres refuses the row and the work item never moves.
func TestLongOutputKeepsItsEnvelopeAndStaysValidUTF8(t *testing.T) {
	for pad := range 3 {
		f := newFlow(t, wifBlueprintFiles())
		long := strings.Repeat("ệ", 40000) + strings.Repeat("x", pad) +
			"\n```aegis-output\n{\"summary\":\"KEPT\",\"outputs\":{}}\n```"
		f.finish(long)
		sr := f.store.runsFor(f.wi.ID)[0]
		if !utf8.ValidString(sr.OutputText) || sr.OutputJSON["summary"] != "KEPT" {
			t.Fatalf("pad %d: valid=%v summary=%v", pad, utf8.ValidString(sr.OutputText), sr.OutputJSON["summary"])
		}
	}
}
