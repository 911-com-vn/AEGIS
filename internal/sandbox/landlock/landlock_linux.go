//go:build linux

package landlock

import (
	"errors"
	"fmt"
	"runtime"
	"syscall"
	"unsafe"
)

// Linux Landlock syscall numbers & ABI v1/v2 flags (zero external dependencies
// for air-gapped sovereign builds; DF-01 inspired by Dify landlock_linux.go).
const (
	sysLandlockCreateRuleset = 444
	sysLandlockAddRule       = 445
	sysLandlockRestrictSelf  = 446

	landlockRulePathBeneath = 1
	landlockCreateVersion   = 1 << 0

	fsExecute    uint64 = 1 << 0
	fsWriteFile  uint64 = 1 << 1
	fsReadFile   uint64 = 1 << 2
	fsReadDir    uint64 = 1 << 3
	fsRemoveDir  uint64 = 1 << 4
	fsRemoveFile uint64 = 1 << 5
	fsMakeChar   uint64 = 1 << 6
	fsMakeDir    uint64 = 1 << 7
	fsMakeReg    uint64 = 1 << 8
	fsMakeSock   uint64 = 1 << 9
	fsMakeFifo   uint64 = 1 << 10
	fsMakeBlock  uint64 = 1 << 11
	fsMakeSym    uint64 = 1 << 12
	fsRefer      uint64 = 1 << 13 // ABI v2 (Linux >= 5.19)

	prSetNoNewPrivs = 38
	oPath           = 0x200000 // Linux O_PATH (not exported in stdlib syscall)
)

type rulesetAttr struct {
	handledAccessFS uint64
}

type pathBeneathAttr struct {
	allowedAccess uint64
	parentFd      int32
}

// GetABIVersion queries the kernel Landlock ABI version (0 if unavailable).
func GetABIVersion() (int, error) {
	v, _, errno := syscall.Syscall(sysLandlockCreateRuleset, 0, 0, landlockCreateVersion)
	if errno != 0 {
		return 0, errno
	}
	return int(v), nil
}

// Restrict applies fail-closed Landlock path isolation. BestEffort is NEVER
// used: any failure returns an error so the runner exits with code 125.
//
// The kernel confines only the calling thread. Restrict therefore locks the
// calling goroutine to its thread and never unlocks it: what that goroutine
// opens or starts afterwards is confined, other goroutines are not.
func Restrict(cfg *Config) error {
	if cfg == nil || cfg.Home == "" {
		return errors.New("landlock: home directory required")
	}
	runtime.LockOSThread()
	abi, err := GetABIVersion()
	if err != nil || abi < 1 {
		return fmt.Errorf("landlock: kernel unsupported (abi=%d err=%v)", abi, err)
	}
	allowRefer := abi >= 2
	roRights := fsExecute | fsReadFile | fsReadDir
	rwNoRefer := roRights | fsWriteFile | fsRemoveDir | fsRemoveFile |
		fsMakeChar | fsMakeDir | fsMakeReg | fsMakeSock | fsMakeFifo | fsMakeBlock | fsMakeSym
	handled := rwNoRefer
	if allowRefer {
		handled |= fsRefer
	}

	attr := rulesetAttr{handledAccessFS: handled}
	rulesetFD, _, errno := syscall.Syscall(sysLandlockCreateRuleset, uintptr(unsafe.Pointer(&attr)), unsafe.Sizeof(attr), 0)
	if errno != 0 {
		return fmt.Errorf("landlock create_ruleset: %w", errno)
	}
	defer func() { _ = syscall.Close(int(rulesetFD)) }()

	homeRights := rwNoRefer
	if allowRefer {
		homeRights |= fsRefer
	}
	// Primary Home/Cwd MUST succeed (fail-closed) and receive REFER only on ABI >= 2.
	if err := addPathRule(int(rulesetFD), cfg.Home, homeRights); err != nil {
		return fmt.Errorf("landlock home %q: %w", cfg.Home, err)
	}
	if cfg.Cwd != "" && cfg.Cwd != cfg.Home {
		if err := addPathRule(int(rulesetFD), cfg.Cwd, homeRights); err != nil {
			return fmt.Errorf("landlock cwd %q: %w", cfg.Cwd, err)
		}
	}
	// What the caller asked for must be there. The default system paths may be
	// absent on a given distribution; any other failure to add them is fatal.
	rules := []struct {
		kind     string
		paths    []string
		rights   uint64
		optional bool
	}{
		// Extra shared RW dirs NEVER receive REFER (blocks cross-dir rename/link escapes).
		{kind: "rw", paths: cfg.RWPaths, rights: rwNoRefer},
		{kind: "scratch", paths: cfg.Scratch, rights: homeRights},
		{kind: "job dir", paths: []string{cfg.JobDir}, rights: roRights},
		{kind: "ro file", paths: cfg.ROFiles, rights: fsReadFile},
		{kind: "ro", paths: cfg.ROPaths, rights: roRights, optional: true},
		{kind: "device", paths: cfg.RWDevFile, rights: fsReadFile | fsWriteFile, optional: true},
	}
	for _, r := range rules {
		for _, p := range r.paths {
			if p == "" {
				continue
			}
			err := addPathRule(int(rulesetFD), p, r.rights)
			if err != nil && !(r.optional && errors.Is(err, syscall.ENOENT)) {
				return fmt.Errorf("landlock %s %q: %w", r.kind, p, err)
			}
		}
	}

	if _, _, errno := syscall.Syscall6(syscall.SYS_PRCTL, prSetNoNewPrivs, 1, 0, 0, 0, 0); errno != 0 {
		return fmt.Errorf("prctl PR_SET_NO_NEW_PRIVS: %w", errno)
	}
	if _, _, errno := syscall.Syscall(sysLandlockRestrictSelf, rulesetFD, 0, 0); errno != 0 {
		return fmt.Errorf("landlock restrict_self: %w", errno)
	}
	return nil
}

func addPathRule(rulesetFD int, path string, rights uint64) error {
	fd, err := syscall.Open(path, oPath|syscall.O_CLOEXEC, 0)
	if err != nil {
		return err
	}
	defer func() { _ = syscall.Close(fd) }()
	pb := pathBeneathAttr{allowedAccess: rights, parentFd: int32(fd)}
	_, _, errno := syscall.Syscall6(sysLandlockAddRule, uintptr(rulesetFD), landlockRulePathBeneath, uintptr(unsafe.Pointer(&pb)), 0, 0, 0)
	if errno != 0 {
		return errno
	}
	return nil
}
