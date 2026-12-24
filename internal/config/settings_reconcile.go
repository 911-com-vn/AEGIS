package config

// F17-Δ19 #297: Preserves unknown keys when reconciling disk settings across
// gateway versions (adapted from Orca settings-file-reconcile.ts).
func ReconcileSettingsMap(existing, incoming map[string]any) map[string]any {
	out := make(map[string]any, len(existing)+len(incoming))
	for k, v := range existing {
		out[k] = v
	}
	for k, v := range incoming {
		out[k] = v
	}
	return out
}
