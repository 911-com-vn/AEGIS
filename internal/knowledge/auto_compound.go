// Package knowledge (auto_compound.go) — F10 auto-compound gate
// (arch §18.1). Pure function: 3-condition truth table.
package knowledge

// Fact carries the inputs to ShouldAutoCompound.
type Fact struct {
	WorkspaceHits int     // distinct workspaces referencing the fact
	Confidence    float64 // current confidence in [0, 1]
	AgeDays       int     // days since the fact was first observed
}

// ShouldAutoCompound returns true iff all three arch §18.1 conditions
// are met: (a) workspace_hits >= 3, (b) confidence >= 0.8,
// (c) age_days <= 7.
func ShouldAutoCompound(f Fact) bool {
	return f.WorkspaceHits >= 3 && f.Confidence >= 0.8 && f.AgeDays <= 7
}
