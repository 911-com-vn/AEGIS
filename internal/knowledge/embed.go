package knowledge

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"math"
)

const embedDim = 1536

// Embedder turns text into a vector of embedDim floats.
type Embedder interface {
	Embed(ctx context.Context, text string) ([]float32, error)
}

// HashEmbedder is a test double: equal texts get equal vectors, and any two
// different texts are unrelated, so it cannot rank by meaning.
type HashEmbedder struct{}

func (HashEmbedder) Embed(_ context.Context, text string) ([]float32, error) {
	return hashVector(text), nil
}

func hashVector(text string) []float32 {
	need := embedDim * 4
	buf := make([]byte, 0, need+sha256.Size)
	prefix := []byte(text)
	var i uint32
	for len(buf) < need {
		h := sha256.New()
		h.Write(prefix)
		var ctr [4]byte
		binary.LittleEndian.PutUint32(ctr[:], i)
		h.Write(ctr[:])
		buf = append(buf, h.Sum(nil)...)
		i++
	}
	vec := make([]float32, embedDim)
	for j := 0; j < embedDim; j++ {
		bits := binary.LittleEndian.Uint32(buf[j*4 : j*4+4])
		v := math.Float32frombits(bits)
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			v = 0
		}
		vec[j] = v
	}
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	norm := math.Sqrt(sum)
	if norm == 0 || math.IsNaN(norm) {
		out := make([]float32, embedDim)
		out[0] = 1
		return out
	}
	for j := range vec {
		vec[j] = float32(float64(vec[j]) / norm)
	}
	return vec
}
