package jobmode

import (
	"fmt"
	"strings"
)

// DF-04: Dual job execution modes matching Dify dify-agent-runtime.
//   - pty: interactive PTY; stdout/stderr merged & sanitized; accepts /input
//   - stdio: stdin /dev/null; stdout (output.log) & stderr (stderr.log) separated; no /input

type Mode string

const (
	ModePTY   Mode = "pty"
	ModeStdio Mode = "stdio"
)

func Parse(raw string) (Mode, error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", string(ModePTY):
		return ModePTY, nil
	case string(ModeStdio):
		return ModeStdio, nil
	default:
		return "", fmt.Errorf("invalid job mode %q (expected pty or stdio)", raw)
	}
}

func (m Mode) AcceptsInput() bool { return m == ModePTY }

func (m Mode) CompleteOnBothEOF(stdoutEOF, stderrEOF bool) bool {
	if m == ModeStdio {
		return stdoutEOF && stderrEOF
	}
	return stdoutEOF
}
