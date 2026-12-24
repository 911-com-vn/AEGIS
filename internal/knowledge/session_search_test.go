package knowledge

import "testing"

func TestSearchSessionDocs(t *testing.T) {
	docs := []SessionDoc{
		{SessionID: "s1", Title: "Redis auth", Body: "Memurai config"},
		{SessionID: "s2", Title: "ACP models", Body: "agy 1.6.3"},
	}
	hits := SearchSessionDocs(docs, "memurai", 0, 10)
	if len(hits) != 1 || hits[0].SessionID != "s1" {
		t.Fatalf("unexpected hits: %+v", hits)
	}
}
