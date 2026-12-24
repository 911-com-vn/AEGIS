package router

import (
	"strings"
	"testing"
)

func TestToolOutputLimitsAndPaging(t *testing.T) {
	txt := strings.Repeat("á", 50)
	p := PageOfText(txt, 10, 15)
	if p.Total != 50 || len([]rune(p.Text)) != 15 || !p.HasMore || p.NextOffset != 25 {
		t.Fatalf("unexpected page: %+v", p)
	}
	capped := CapToolOutput(txt, "pass offset=20", 20)
	if !strings.Contains(capped, "truncated at 20 of 50 characters. pass offset=20") {
		t.Fatalf("missing truncation hint: %q", capped)
	}
}
