package eval

import (
	"strings"
	"testing"
)

func TestBuildListTrialsQuery(t *testing.T) {
	qNoCursor, argsNoCursor := buildListTrialsQuery("run_1", "", 50)
	if strings.Contains(qNoCursor, "='' OR") || strings.Contains(qNoCursor, "id >") {
		t.Fatalf("unpaginated query should omit cursor predicate: %s", qNoCursor)
	}
	if len(argsNoCursor) != 2 || argsNoCursor[1] != 51 {
		t.Fatalf("unexpected args without cursor: %v", argsNoCursor)
	}

	qCursor, argsCursor := buildListTrialsQuery("run_1", "tr_10", 50)
	if !strings.Contains(qCursor, "AND id > $2") || strings.Contains(qCursor, "='' OR") {
		t.Fatalf("paginated query unexpected: %s", qCursor)
	}
	if len(argsCursor) != 3 || argsCursor[1] != "tr_10" || argsCursor[2] != 51 {
		t.Fatalf("unexpected args with cursor: %v", argsCursor)
	}
}

func BenchmarkBuildListTrialsQuery(b *testing.B) {
	for i := 0; i < b.N; i++ {
		q, args := buildListTrialsQuery("run_1", "tr_10", 50)
		if q == "" || len(args) == 0 {
			b.Fatal("empty")
		}
	}
}
