package workitem

import (
	"strings"
	"testing"
	"time"
)

func TestBuildOutUntilQuery(t *testing.T) {
	now := time.Now()
	qWithEngine, argsWithEngine := buildOutUntilQuery("ws_1", "wi_1", "claude", now)
	if strings.Contains(qWithEngine, "= '' OR") || !strings.Contains(qWithEngine, "AND engine = $3") {
		t.Fatalf("unexpected engine-scoped query: %s", qWithEngine)
	}
	if len(argsWithEngine) != 4 || argsWithEngine[2] != "claude" {
		t.Fatalf("unexpected args with engine: %v", argsWithEngine)
	}

	qEmpty, argsEmpty := buildOutUntilQuery("ws_1", "wi_1", "", now)
	if strings.Contains(qEmpty, "= '' OR") || !strings.Contains(qEmpty, "out_until > $3") {
		t.Fatalf("unexpected empty-engine query: %s", qEmpty)
	}
	if len(argsEmpty) != 3 {
		t.Fatalf("unexpected args without engine: %v", argsEmpty)
	}
}

func BenchmarkBuildOutUntilQuery(b *testing.B) {
	now := time.Now()
	for i := 0; i < b.N; i++ {
		q, args := buildOutUntilQuery("ws_1", "wi_1", "claude", now)
		if q == "" || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
