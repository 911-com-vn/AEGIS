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
}
