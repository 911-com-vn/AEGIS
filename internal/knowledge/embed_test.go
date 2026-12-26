package knowledge

import (
	"math"
	"testing"
)

func TestHashEmbedderStableAndSized(t *testing.T) {
	var h HashEmbedder
	a, _ := h.Embed(t.Context(), "hello grounding")
	b, _ := h.Embed(t.Context(), "hello grounding")
	c, _ := h.Embed(t.Context(), "other text")
	if len(a) != 1536 || len(b) != 1536 || len(c) != 1536 {
		t.Fatalf("len a=%d b=%d c=%d", len(a), len(b), len(c))
	}
	same := true
	diff := false
	var sum float64
	for i := range a {
		if math.IsNaN(float64(a[i])) {
			t.Fatalf("NaN at %d", i)
		}
		if a[i] != b[i] {
			same = false
		}
		if a[i] != c[i] {
			diff = true
		}
		sum += float64(a[i]) * float64(a[i])
	}
	if !same {
		t.Fatal("same input produced different vectors")
	}
	if !diff {
		t.Fatal("different inputs produced identical vectors")
	}
	norm := math.Sqrt(sum)
	if math.Abs(norm-1) > 1e-4 {
		t.Fatalf("L2 norm %v want ~1", norm)
	}
}

var _ Embedder = HashEmbedder{}
