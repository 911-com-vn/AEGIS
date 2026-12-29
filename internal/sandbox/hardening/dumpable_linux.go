//go:build linux

package hardening

import "syscall"

const prSetDumpable = 4

// DisableDumpable sets PR_SET_DUMPABLE=0 after startup sockets are bound
// (DF-02, inspired by Dify dify-agent-runtime/internal/server/hardening_linux.go).
// Prevents same-UID job processes from reading /proc/<pid>/mem or ptrace-attaching.
func DisableDumpable() error {
	_, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetDumpable, 0, 0, 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
