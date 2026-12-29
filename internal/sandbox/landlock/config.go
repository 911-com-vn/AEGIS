package landlock

import "errors"

// ExitCodeLandlockFailed matches Dify dify-agent-runtime fail-closed exit code (DF-01).
const ExitCodeLandlockFailed = 125

// ErrUnsupportedPlatform is returned on non-Linux hosts where Landlock is unavailable.
var ErrUnsupportedPlatform = errors.New("landlock unsupported on this platform")

// Config defines per-job Landlock filesystem isolation rules (DF-01).
type Config struct {
	Home      string
	Cwd       string
	JobDir    string
	RWPaths   []string // extra RW dirs WITHOUT LANDLOCK_ACCESS_FS_REFER
	Scratch   []string // dirs private to this job: RW with REFER, like Home
	ROPaths   []string
	ROFiles   []string // per-job token files (e.g. tunnel token 0600)
	RWDevFile []string
}

// DefaultConfig returns safe defaults isolating a job strictly to Home + Cwd.
func DefaultConfig(home, cwd string, roFiles ...string) *Config {
	return &Config{
		Home:    home,
		Cwd:     cwd,
		ROPaths: []string{"/usr", "/bin", "/sbin", "/lib", "/lib64", "/etc", "/proc", "/snap"},
		ROFiles: append([]string(nil), roFiles...),
		RWDevFile: []string{
			"/dev/null", "/dev/zero", "/dev/urandom", "/dev/random", "/dev/tty",
		},
	}
}
