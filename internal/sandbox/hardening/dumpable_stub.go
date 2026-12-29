//go:build !linux

package hardening

// DisableDumpable is a no-op on non-Linux hosts.
func DisableDumpable() error { return nil }
