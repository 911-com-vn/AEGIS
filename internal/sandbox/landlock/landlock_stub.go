//go:build !linux

package landlock

// GetABIVersion always returns 0 on non-Linux hosts.
func GetABIVersion() (int, error) {
	return 0, ErrUnsupportedPlatform
}

// Restrict returns ErrUnsupportedPlatform on non-Linux hosts.
func Restrict(_ *Config) error {
	return ErrUnsupportedPlatform
}
