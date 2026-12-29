package knowledge

// GapSignal is the retrieval quality of a run (F12 D8), counted by Guarded.
type GapSignal struct {
	Hits      int     `json:"hits"`
	Misses    int     `json:"misses"`
	TopScore  float64 `json:"top_score"`
	Succeeded bool    `json:"succeeded"`
}
