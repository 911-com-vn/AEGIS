// Package knowledge (symbolic.go) — F10 Mermaid Symbolic Memory
// enable gate (arch §18.2). Pure functions only.
package knowledge

// SymbolicRegistry holds the 24h compression ratio per log type.
// Dev: in-process map; production: Prometheus-backed (F11 metric
// `aegis.symbolic.compression_ratio`).
type SymbolicRegistry struct {
	ratios map[string]float64
}

// NewSymbolicRegistry returns an empty registry.
func NewSymbolicRegistry() *SymbolicRegistry {
	return &SymbolicRegistry{ratios: map[string]float64{}}
}

// Set records the 24h compression ratio for a log type.
func (r *SymbolicRegistry) Set(logType string, ratio float64) {
	r.ratios[logType] = ratio
}

// Get returns the recorded ratio and whether it was set.
func (r *SymbolicRegistry) Get(logType string) (float64, bool) {
	v, ok := r.ratios[logType]
	return v, ok
}

// SymbolicThreshold is the spec's enable cutoff: `compression_ratio > 1.5`.
const SymbolicThreshold = 1.5

// EnableSymbolicCompression returns true when the 24h pilot shows
// aegis.symbolic.compression_ratio > 1.5 for the given log type.
// Unknown log types return false (no data, no enable).
func EnableSymbolicCompression(logType string, reg *SymbolicRegistry) bool {
	ratio, ok := reg.Get(logType)
	if !ok {
		return false
	}
	return ratio > SymbolicThreshold
}
