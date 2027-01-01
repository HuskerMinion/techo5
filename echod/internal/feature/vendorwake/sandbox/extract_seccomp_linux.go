//go:build linux

package sandbox

import (
	"fmt"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// auditArchAArch64 is AUDIT_ARCH_AARCH64 from linux/audit.h:
	// EM_AARCH64 (183) | __AUDIT_ARCH_64BIT (0x80000000) | __AUDIT_ARCH_LE (0x40000000).
	auditArchAArch64 uint32 = 0xc00000b7

	seccompDataArg0Hi uint32 = 20 // upper 32 bits of seccomp_data.args[0] on little-endian 64-bit
	seccompDataArg1Hi uint32 = 28 // upper 32 bits of seccomp_data.args[1] on little-endian 64-bit
	seccompDataArg2Hi uint32 = 36 // upper 32 bits of seccomp_data.args[2] on little-endian 64-bit

	// seccomp(2) operation and flags from linux/seccomp.h.
	seccompSetModeFilter   uintptr = 1 // SECCOMP_SET_MODE_FILTER
	seccompFilterFlagTsync uintptr = 1 // SECCOMP_FILTER_FLAG_TSYNC (Linux 3.17+)

	// SECCOMP_RET_KILL_PROCESS (Linux 4.14+) kills the entire thread group.
	// On older kernels (3.18/4.4/4.9), we fall back to seccompRetKill (0x0).
	seccompRetKillProcess uint32 = 0x80000000

	// Missing ARM EABI constant not already in seccomp_linux.go.
	armSysRestartSyscall uint32 = 0
)

// ARM64 (asm-generic/unistd.h) syscall numbers for the confined Go parser child.
// Pinned against golang.org/x/sys/unix on GOARCH=arm64 in extract_seccomp_arm64_test.go.
const (
	arm64SysEventfd2         uint32 = 19
	arm64SysEpollCreate1     uint32 = 20
	arm64SysEpollCtl         uint32 = 21
	arm64SysEpollPwait       uint32 = 22
	arm64SysFcntl            uint32 = 25
	arm64SysClose            uint32 = 57
	arm64SysRead             uint32 = 63
	arm64SysWrite            uint32 = 64
	arm64SysReadv            uint32 = 65
	arm64SysWritev           uint32 = 66
	arm64SysExit             uint32 = 93
	arm64SysExitGroup        uint32 = 94
	arm64SysSetTidAddress    uint32 = 96
	arm64SysFutex            uint32 = 98
	arm64SysSetRobustList    uint32 = 99
	arm64SysNanosleep        uint32 = 101
	arm64SysClockGettime     uint32 = 113
	arm64SysClockGetres      uint32 = 114
	arm64SysClockNanosleep   uint32 = 115
	arm64SysSchedGetaffinity uint32 = 123
	arm64SysSchedYield       uint32 = 124
	arm64SysRestartSyscall   uint32 = 128
	arm64SysTgkill           uint32 = 131
	arm64SysSigaltstack      uint32 = 132
	arm64SysRtSigaction      uint32 = 134
	arm64SysRtSigprocmask    uint32 = 135
	arm64SysRtSigreturn      uint32 = 139
	arm64SysGetpid           uint32 = 172
	arm64SysGettid           uint32 = 178
	arm64SysBrk              uint32 = 214
	arm64SysMunmap           uint32 = 215
	arm64SysClone            uint32 = 220
	arm64SysMmap             uint32 = 222
	arm64SysMprotect         uint32 = 226
	arm64SysMadvise          uint32 = 233
	arm64SysGetrandom        uint32 = 278
)

type extractSyscallEntry struct {
	name string
	nr   uint32
}

// extractARM64AllowedSyscalls is the unconditional allow-list for the confined
// Go parser child on ARM64 (Echo Show/Spot). No filesystem open, socket, exec,
// ptrace, mount, or ioctl syscalls are permitted. mmap, mprotect, tgkill,
// clone, and fcntl are restricted by conditional argument filters below. prctl
// is left out, as on 32-bit ARM (see extractARMAllowedSyscalls).
var extractARM64AllowedSyscalls = []extractSyscallEntry{
	{"read", arm64SysRead},
	{"write", arm64SysWrite},
	{"readv", arm64SysReadv},
	{"writev", arm64SysWritev},
	{"close", arm64SysClose},
	{"munmap", arm64SysMunmap},
	{"madvise", arm64SysMadvise},
	{"brk", arm64SysBrk},
	{"futex", arm64SysFutex},
	{"rt_sigaction", arm64SysRtSigaction},
	{"rt_sigprocmask", arm64SysRtSigprocmask},
	{"rt_sigreturn", arm64SysRtSigreturn},
	{"sigaltstack", arm64SysSigaltstack},
	{"exit", arm64SysExit},
	{"exit_group", arm64SysExitGroup},
	{"sched_yield", arm64SysSchedYield},
	{"sched_getaffinity", arm64SysSchedGetaffinity},
	{"nanosleep", arm64SysNanosleep},
	{"clock_nanosleep", arm64SysClockNanosleep},
	{"clock_gettime", arm64SysClockGettime},
	{"clock_getres", arm64SysClockGetres},
	{"gettid", arm64SysGettid},
	{"getpid", arm64SysGetpid},
	{"set_tid_address", arm64SysSetTidAddress},
	{"set_robust_list", arm64SysSetRobustList},
	{"restart_syscall", arm64SysRestartSyscall},
	{"epoll_create1", arm64SysEpollCreate1},
	{"epoll_ctl", arm64SysEpollCtl},
	{"epoll_pwait", arm64SysEpollPwait},
	{"eventfd2", arm64SysEventfd2},
	{"getrandom", arm64SysGetrandom},
}

// extractARMAllowedSyscalls is the unconditional allow-list for the confined Go
// parser child on 32-bit ARM EABI (Echo Dots). No filesystem open, socket,
// exec, ptrace, mount, or ioctl syscalls are permitted. mmap2, mprotect, tgkill,
// clone, and fcntl/fcntl64 are restricted by conditional argument filters below.
// prctl is left out: vendorwake-exec is built with the Go runtime's naming of
// memory mappings off (cmd/vendorwake-exec/godebug.go), its only prctl after
// confinement.
var extractARMAllowedSyscalls = []extractSyscallEntry{
	{"read", armSysRead},
	{"write", armSysWrite},
	{"readv", armSysReadv},
	{"writev", armSysWritev},
	{"close", armSysClose},
	{"munmap", armSysMunmap},
	{"madvise", armSysMadvise},
	{"brk", armSysBrk},
	{"futex", armSysFutex},
	// The Go runtime uses futex_time64 instead on kernels 5.1 and later (Show 8 2nd gen on 6.18); without
	// it the child was killed on its first wait and the setup page said it could not read the file.
	{"futex_time64", armSysFutexTime64},
	{"rt_sigaction", armSysRtSigaction},
	{"rt_sigprocmask", armSysRtSigprocmask},
	{"rt_sigreturn", armSysRtSigreturn},
	{"sigreturn", armSysSigreturn},
	{"sigaltstack", armSysSigaltstack},
	{"exit", armSysExit},
	{"exit_group", armSysExitGroup},
	{"sched_yield", armSysSchedYield},
	{"sched_getaffinity", armSysSchedGetaffinity},
	{"nanosleep", armSysNanosleep},
	{"clock_nanosleep", armSysClockNanosleep},
	{"clock_gettime", armSysClockGettime},
	{"clock_getres", armSysClockGetres},
	{"gettid", armSysGettid},
	{"getpid", armSysGetpid},
	{"set_tid_address", armSysSetTidAddress},
	{"set_robust_list", armSysSetRobustList},
	{"restart_syscall", armSysRestartSyscall},
	{"epoll_create1", armSysEpollCreate1},
	{"epoll_ctl", armSysEpollCtl},
	{"epoll_pwait", armSysEpollPwait},
	{"epoll_wait", armSysEpollWait},
	{"eventfd2", armSysEventfd2},
	{"getrandom", armSysGetrandom},
}

// buildExtractSeccompFilter constructs a classic BPF seccomp-bpf allow-list
// program for the confined Go parser child on GOARCH "arm64" or "arm".
// Any syscall outside the allow-list (and any wrong architecture) triggers
// defaultKill (SECCOMP_RET_KILL_PROCESS on Linux 4.14+, SECCOMP_RET_KILL on
// older kernels). selfTGID must be the process's own TGID in its PID namespace
// so tgkill is restricted to threads of this process only.
func buildExtractSeccompFilter(goarch string, defaultKill, selfTGID uint32) ([]unix.SockFilter, error) {
	if selfTGID == 0 {
		return nil, fmt.Errorf("extract seccomp filter requires non-zero selfTGID")
	}
	switch goarch {
	case "arm64":
		return buildExtractARM64Filter(defaultKill, selfTGID), nil
	case "arm":
		return buildExtractARMFilter(defaultKill, selfTGID), nil
	default:
		return nil, fmt.Errorf("extract seccomp filter unsupported on architecture %q", goarch)
	}
}

func buildExtractARM64Filter(defaultKill, selfTGID uint32) []unix.SockFilter {
	const (
		ldW    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jmpEQ  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jmpSet = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		retK   = unix.BPF_RET | unix.BPF_K
	)

	nAllowed := len(extractARM64AllowedSyscalls)
	c := 4 + nAllowed // clone block start (7 instructions: c+0..c+6)
	m := c + 7        // mmap/mprotect block start (6 instructions: m+0..m+5)
	t := m + 6        // tgkill block start (5 instructions: t+0..t+4)
	f := t + 5        // fcntl block start (6 instructions: f+0..f+5)
	allowIdx := f + 6
	denyIdx := f + 7

	if allowIdx-5 > 255 {
		panic("extract arm64 seccomp allow-list exceeds classic BPF 8-bit jump offset")
	}

	filter := make([]unix.SockFilter, 0, denyIdx+1)
	filter = append(filter,
		unix.SockFilter{Code: ldW, K: seccompDataArchOff},
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: auditArchAArch64},
		unix.SockFilter{Code: retK, K: defaultKill},
		unix.SockFilter{Code: ldW, K: seccompDataNrOff},
	)

	for i, sc := range extractARM64AllowedSyscalls {
		idx := 4 + i
		filter = append(filter, unix.SockFilter{
			Code: jmpEQ,
			Jt:   uint8(allowIdx - (idx + 1)),
			Jf:   0,
			K:    sc.nr,
		})
	}

	// clone(flags, ...): threads only (args[0] hi == 0, no CLONE_NEW*,
	// CLONE_THREAD and CLONE_VM both set).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 6, K: arm64SysClone},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Hi},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (c + 3)), K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpSet, Jt: uint8(denyIdx - (c + 5)), Jf: 0, K: cloneNewMask},
		unix.SockFilter{Code: jmpSet, Jt: 0, Jf: uint8(denyIdx - (c + 6)), K: uint32(unix.CLONE_THREAD)},
		unix.SockFilter{Code: jmpSet, Jt: uint8(allowIdx - (c + 7)), Jf: uint8(denyIdx - (c + 7)), K: uint32(unix.CLONE_VM)},
	)

	// mmap/mprotect(..., prot, ...): reject PROT_EXEC and non-zero high bits in args[2].
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: arm64SysMmap},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 4, K: arm64SysMprotect},
		unix.SockFilter{Code: ldW, K: seccompDataArg2Hi},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (m + 4)), K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg2Lo},
		unix.SockFilter{Code: jmpSet, Jt: uint8(denyIdx - (m + 6)), Jf: uint8(allowIdx - (m + 6)), K: uint32(unix.PROT_EXEC)},
	)

	// tgkill(tgid, tid, sig): allow signaling own thread group only (args[0] == selfTGID).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 4, K: arm64SysTgkill},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Hi},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (t + 3)), K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (t + 5)), Jf: uint8(denyIdx - (t + 5)), K: selfTGID},
	)

	// fcntl(fd, cmd, ...): allow F_GETFL and F_SETFL only (args[1] hi == 0).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (f + 1)), K: arm64SysFcntl},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Hi},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (f + 3)), K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (f + 5)), Jf: 0, K: uint32(unix.F_GETFL)},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (f + 6)), Jf: uint8(denyIdx - (f + 6)), K: uint32(unix.F_SETFL)},
	)

	if len(filter) != allowIdx {
		panic("extract arm64 seccomp filter index mismatch")
	}
	filter = append(filter,
		unix.SockFilter{Code: retK, K: seccompRetAllow},
		unix.SockFilter{Code: retK, K: defaultKill},
	)
	return filter
}

func buildExtractARMFilter(defaultKill, selfTGID uint32) []unix.SockFilter {
	const (
		ldW    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jmpEQ  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jmpSet = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		retK   = unix.BPF_RET | unix.BPF_K
	)

	nAllowed := len(extractARMAllowedSyscalls)
	c := 4 + nAllowed // clone block start (5 instructions: c+0..c+4)
	m := c + 5        // mmap2/mprotect block start (4 instructions: m+0..m+3)
	t := m + 4        // tgkill block start (3 instructions: t+0..t+2)
	f := t + 3        // fcntl/fcntl64 block start (5 instructions: f+0..f+4)
	allowIdx := f + 5
	denyIdx := f + 6

	if allowIdx-5 > 255 {
		panic("extract arm seccomp allow-list exceeds classic BPF 8-bit jump offset")
	}

	filter := make([]unix.SockFilter, 0, denyIdx+1)
	filter = append(filter,
		unix.SockFilter{Code: ldW, K: seccompDataArchOff},
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: auditArchARM},
		unix.SockFilter{Code: retK, K: defaultKill},
		unix.SockFilter{Code: ldW, K: seccompDataNrOff},
	)

	for i, sc := range extractARMAllowedSyscalls {
		idx := 4 + i
		filter = append(filter, unix.SockFilter{
			Code: jmpEQ,
			Jt:   uint8(allowIdx - (idx + 1)),
			Jf:   0,
			K:    sc.nr,
		})
	}

	// clone(flags, ...): threads only (no CLONE_NEW*, CLONE_THREAD and CLONE_VM set).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 4, K: armSysClone},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpSet, Jt: uint8(denyIdx - (c + 3)), Jf: 0, K: cloneNewMask},
		unix.SockFilter{Code: jmpSet, Jt: 0, Jf: uint8(denyIdx - (c + 4)), K: uint32(unix.CLONE_THREAD)},
		unix.SockFilter{Code: jmpSet, Jt: uint8(allowIdx - (c + 5)), Jf: uint8(denyIdx - (c + 5)), K: uint32(unix.CLONE_VM)},
	)

	// mmap2/mprotect(..., prot, ...): reject PROT_EXEC in args[2].
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: armSysMmap2},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysMprotect},
		unix.SockFilter{Code: ldW, K: seccompDataArg2Lo},
		unix.SockFilter{Code: jmpSet, Jt: uint8(denyIdx - (m + 4)), Jf: uint8(allowIdx - (m + 4)), K: uint32(unix.PROT_EXEC)},
	)

	// tgkill(tgid, tid, sig): allow signaling own thread group only (args[0] == selfTGID).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysTgkill},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (t + 3)), Jf: uint8(denyIdx - (t + 3)), K: selfTGID},
	)

	// fcntl/fcntl64(fd, cmd, ...): allow F_GETFL and F_SETFL only.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: armSysFcntl},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (f + 2)), K: armSysFcntl64},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (f + 4)), Jf: 0, K: uint32(unix.F_GETFL)},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (f + 5)), Jf: uint8(denyIdx - (f + 5)), K: uint32(unix.F_SETFL)},
	)

	if len(filter) != allowIdx {
		panic("extract arm seccomp filter index mismatch")
	}
	filter = append(filter,
		unix.SockFilter{Code: retK, K: seccompRetAllow},
		unix.SockFilter{Code: retK, K: defaultKill},
	)
	return filter
}

// extractSeccompKillAction selects SECCOMP_RET_KILL_PROCESS on Linux 4.14+ so a
// seccomp violation terminates the entire thread group immediately. On older
// Echo kernels (3.18/4.4/4.9) where SECCOMP_RET_KILL_PROCESS is unsupported, it
// falls back to SECCOMP_RET_KILL (thread kill); on those kernels, the parent's
// read deadlines and process-group SIGKILL clean up any remaining threads.
func extractSeccompKillAction() uint32 {
	if err := seccompActionProbe(seccompRetKillProcess); err == nil {
		return seccompRetKillProcess
	}
	return seccompRetKill
}

// installExtractSeccompFilter installs the parser allow-list filter across ALL
// threads of the Go runtime atomically via seccomp(SECCOMP_SET_MODE_FILTER,
// SECCOMP_FILTER_FLAG_TSYNC, ...). PR_SET_NO_NEW_PRIVS must already be set.
func installExtractSeccompFilter(goarch string) error {
	filter, err := buildExtractSeccompFilter(goarch, extractSeccompKillAction(), uint32(unix.Getpid()))
	if err != nil {
		return err
	}
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	r1, _, errno := syscall.Syscall(
		unix.SYS_SECCOMP,
		seccompSetModeFilter,
		seccompFilterFlagTsync,
		uintptr(unsafe.Pointer(&prog)),
	)
	runtime.KeepAlive(filter)
	if errno != 0 {
		return fmt.Errorf("seccomp(TSYNC): %w", errno)
	}
	if r1 != 0 {
		return fmt.Errorf("seccomp(TSYNC): failed to synchronize thread %d", r1)
	}
	return nil
}
