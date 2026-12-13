//go:build linux

package vendorwake

import (
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// auditArchARM is AUDIT_ARCH_ARM from linux/audit.h: EM_ARM (40) | __AUDIT_ARCH_LE (0x40000000).
	// The helper binary is always 32-bit ARM EABI, even on the 64-bit kernels of Dot 3 and Input.
	auditArchARM uint32 = 0x40000028

	seccompDataNrOff   uint32 = 0  // offsetof(struct seccomp_data, nr)
	seccompDataArchOff uint32 = 4  // offsetof(struct seccomp_data, arch)
	seccompDataArg0Lo  uint32 = 16 // offsetof(struct seccomp_data, args[0]) on little-endian ARM

	// SECCOMP_RET_KILL (0x00000000) is supported on every Linux kernel since 3.5,
	// including the 3.18/4.4/4.9 Amazon kernels that predate SECCOMP_RET_KILL_PROCESS.
	seccompRetKill  uint32 = 0x00000000
	seccompRetErrno uint32 = 0x00050000
	seccompRetLog   uint32 = 0x7ffc0000
	seccompRetAllow uint32 = 0x7fff0000

	// cloneNewMask covers every CLONE_NEW* namespace flag valid in clone(2):
	// CLONE_NEWNS (0x20000), CLONE_NEWCGROUP (0x2000000), CLONE_NEWUTS (0x4000000),
	// CLONE_NEWIPC (0x8000000), CLONE_NEWUSER (0x10000000), CLONE_NEWPID (0x20000000),
	// CLONE_NEWNET (0x40000000).
	cloneNewMask uint32 = 0x7e020000

	// prSetVMA is PR_SET_VMA (0x53564d41), used by Android bionic to name
	// anonymous memory mappings (stacks, allocator arenas).
	prSetVMA uint32 = 0x53564d41
)

// ARM EABI syscall numbers (arch/arm/tools/syscall.tbl). Kept as explicit
// constants so the filter always targets the 32-bit ARM helper even when unit
// tests run on an amd64 or arm64 host; seccomp_arm_test.go pins every standard
// number against golang.org/x/sys/unix when GOARCH=arm.
const (
	// Process lifecycle and exec.
	armSysExit          uint32 = 1
	armSysExecve        uint32 = 11
	armSysExitGroup     uint32 = 248
	armSysSetTidAddress uint32 = 256
	armSysTgkill        uint32 = 268
	armSysSetRobustList uint32 = 338

	// File and pipe I/O (fds 0-2 and read-only files under /system).
	armSysRead       uint32 = 3
	armSysWrite      uint32 = 4
	armSysOpen       uint32 = 5
	armSysClose      uint32 = 6
	armSysLseek      uint32 = 19
	armSysFcntl      uint32 = 55
	armSysFstat      uint32 = 108
	armSysLlseek     uint32 = 140
	armSysReadv      uint32 = 145
	armSysWritev     uint32 = 146
	armSysPread64    uint32 = 180
	armSysStat64     uint32 = 195
	armSysLstat64    uint32 = 196
	armSysFstat64    uint32 = 197
	armSysGetdents64 uint32 = 217
	armSysFcntl64    uint32 = 221
	armSysOpenat     uint32 = 322
	armSysFstatat64  uint32 = 327
	armSysReadlinkat uint32 = 332
	armSysFaccessat  uint32 = 334
	armSysStatx      uint32 = 397

	// Memory management (dlopen, linker, allocator, worker stacks).
	armSysBrk        uint32 = 45
	armSysMunmap     uint32 = 91
	armSysMprotect   uint32 = 125
	armSysMremap     uint32 = 163
	armSysMmap2      uint32 = 192
	armSysMadvise    uint32 = 220
	armSysMembarrier uint32 = 389

	// Synchronization, scheduling, and thread creation.
	armSysClone            uint32 = 120
	armSysSchedYield       uint32 = 158
	armSysFutex            uint32 = 240
	armSysSchedGetaffinity uint32 = 242
	armSysRseq             uint32 = 398

	// Time and entropy.
	armSysGettimeofday   uint32 = 78
	armSysNanosleep      uint32 = 162
	armSysClockGettime   uint32 = 263
	armSysClockGetres    uint32 = 264
	armSysClockNanosleep uint32 = 265
	armSysGetrandom      uint32 = 384

	// Process and thread identity queries.
	armSysGetpid    uint32 = 20
	armSysGetuid    uint32 = 24
	armSysGetgid    uint32 = 47
	armSysGeteuid   uint32 = 49
	armSysGetegid   uint32 = 50
	armSysGetppid   uint32 = 64
	armSysGetuid32  uint32 = 199
	armSysGetgid32  uint32 = 200
	armSysGeteuid32 uint32 = 201
	armSysGetegid32 uint32 = 202
	armSysGettid    uint32 = 224

	// Signals and thread naming/VMA control.
	armSysSigreturn     uint32 = 119
	armSysPrctl         uint32 = 172
	armSysRtSigreturn   uint32 = 173
	armSysRtSigaction   uint32 = 174
	armSysRtSigprocmask uint32 = 175
	armSysSigaltstack   uint32 = 186

	// ARM private syscalls (__ARM_NR_BASE = 0x0f0000).
	armSysCacheflush uint32 = 0x0f0002
	armSysSetTLS     uint32 = 0x0f0005
)

type armSyscallEntry struct {
	name string
	nr   uint32
}

// armAllowedSyscalls is the unconditional allow-list for the 32-bit ARM bionic
// pryon_stream helper. Everything not listed here (or allowed conditionally
// below for clone and prctl) returns SECCOMP_RET_ERRNO|EPERM by default,
// including fork, vfork, clone3, ioctl, socket*, mount*, ptrace, keyctl, bpf,
// perf_event_open, io_uring_*, userfaultfd, syslog, SysV IPC, kexec_file_load,
// and personality.
var armAllowedSyscalls = []armSyscallEntry{
	// Process lifecycle and single execve into /pryon_stream right after the
	// filter is installed inside the read-only chroot with NO_NEW_PRIVS.
	{"exit", armSysExit},
	{"execve", armSysExecve},
	{"exit_group", armSysExitGroup},
	{"set_tid_address", armSysSetTidAddress},
	{"tgkill", armSysTgkill},
	{"set_robust_list", armSysSetRobustList},

	// Pipe and read-only /system file I/O (linker, dlopen, model loading).
	{"read", armSysRead},
	{"write", armSysWrite},
	{"open", armSysOpen},
	{"close", armSysClose},
	{"lseek", armSysLseek},
	{"fcntl", armSysFcntl},
	{"fstat", armSysFstat},
	{"_llseek", armSysLlseek},
	{"readv", armSysReadv},
	{"writev", armSysWritev},
	{"pread64", armSysPread64},
	{"stat64", armSysStat64},
	{"lstat64", armSysLstat64},
	{"fstat64", armSysFstat64},
	{"getdents64", armSysGetdents64},
	{"fcntl64", armSysFcntl64},
	{"openat", armSysOpenat},
	{"fstatat64", armSysFstatat64},
	{"readlinkat", armSysReadlinkat},
	{"faccessat", armSysFaccessat},
	{"statx", armSysStatx},

	// Memory management for the bionic linker, allocator, and Pryon model maps.
	{"brk", armSysBrk},
	{"munmap", armSysMunmap},
	{"mprotect", armSysMprotect},
	{"mremap", armSysMremap},
	{"mmap2", armSysMmap2},
	{"madvise", armSysMadvise},
	{"membarrier", armSysMembarrier},

	// Synchronization and scheduler hints.
	{"sched_yield", armSysSchedYield},
	{"futex", armSysFutex},
	{"sched_getaffinity", armSysSchedGetaffinity},

	// Clocks, sleep, and entropy.
	{"gettimeofday", armSysGettimeofday},
	{"nanosleep", armSysNanosleep},
	{"clock_gettime", armSysClockGettime},
	{"clock_getres", armSysClockGetres},
	{"clock_nanosleep", armSysClockNanosleep},
	{"getrandom", armSysGetrandom},

	// Read-only process and thread identity queries.
	{"getpid", armSysGetpid},
	{"getuid", armSysGetuid},
	{"getgid", armSysGetgid},
	{"geteuid", armSysGeteuid},
	{"getegid", armSysGetegid},
	{"getppid", armSysGetppid},
	{"getuid32", armSysGetuid32},
	{"getgid32", armSysGetgid32},
	{"geteuid32", armSysGeteuid32},
	{"getegid32", armSysGetegid32},
	{"gettid", armSysGettid},

	// Signal setup and return.
	{"sigreturn", armSysSigreturn},
	{"rt_sigreturn", armSysRtSigreturn},
	{"rt_sigaction", armSysRtSigaction},
	{"rt_sigprocmask", armSysRtSigprocmask},
	{"sigaltstack", armSysSigaltstack},

	// ARM private syscalls required by the bionic linker and pthreads.
	{"__ARM_NR_cacheflush", armSysCacheflush},
	{"__ARM_NR_set_tls", armSysSetTLS},
}

// buildSeccompFilter returns the classic BPF seccomp allow-list program for
// the 32-bit ARM helper:
//  1. Require seccomp_data.arch == AUDIT_ARCH_ARM, else SECCOMP_RET_KILL.
//  2. Return SECCOMP_RET_ALLOW for every syscall in armAllowedSyscalls.
//  3. For clone, allow only thread creation (CLONE_THREAD and CLONE_VM both
//     set, and no CLONE_NEW* bits set); deny process forks and new namespaces.
//  4. For prctl, allow only PR_SET_NAME, PR_GET_NAME, and PR_SET_VMA.
//  5. For rseq, return SECCOMP_RET_ERRNO|ENOSYS so libc cleanly disables it.
//  6. Default to SECCOMP_RET_ERRNO|EPERM (or SECCOMP_RET_LOG when logOnly is
//     true for the root-only vendor-wake-test debug mode).
func buildSeccompFilter(logOnly bool) []unix.SockFilter {
	const (
		ldW    = unix.BPF_LD | unix.BPF_W | unix.BPF_ABS
		jmpEQ  = unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K
		jmpSet = unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K
		retK   = unix.BPF_RET | unix.BPF_K
	)

	defaultRet := seccompRetErrno | uint32(unix.EPERM)
	if logOnly {
		defaultRet = seccompRetLog
	}

	nAllowed := len(armAllowedSyscalls)
	// Layout:
	//   [0..2]           arch check + KILL
	//   [3]              load syscall nr
	//   [4..4+nAllowed-1] unconditional allow checks -> jump to allowIdx
	//   [c+0..c+4]       clone check (CLONE_THREAD && CLONE_VM && !CLONE_NEW*)
	//   [c+5..c+9]       prctl check (PR_SET_NAME / PR_GET_NAME / PR_SET_VMA)
	//   [c+10]           rseq -> enosysIdx, else denyIdx
	//   [c+11]           RET ALLOW
	//   [c+12]           RET ERRNO|ENOSYS
	//   [c+13]           RET defaultRet (ERRNO|EPERM or LOG)
	c := 4 + nAllowed
	allowIdx := c + 11
	enosysIdx := c + 12
	denyIdx := c + 13

	if allowIdx-5 > 255 {
		panic("seccomp allow-list exceeds classic BPF 8-bit jump offset")
	}

	filter := make([]unix.SockFilter, 0, c+14)
	filter = append(filter,
		unix.SockFilter{Code: ldW, K: seccompDataArchOff},
		unix.SockFilter{Code: jmpEQ, Jt: 1, Jf: 0, K: auditArchARM},
		unix.SockFilter{Code: retK, K: seccompRetKill},
		unix.SockFilter{Code: ldW, K: seccompDataNrOff},
	)

	for i, sc := range armAllowedSyscalls {
		idx := 4 + i
		jumpToAllow := allowIdx - (idx + 1)
		filter = append(filter, unix.SockFilter{
			Code: jmpEQ,
			Jt:   uint8(jumpToAllow),
			Jf:   0,
			K:    sc.nr,
		})
	}

	// Conditional check for clone(flags, ...): allow only pthread creation
	// (CLONE_THREAD and CLONE_VM both set, and no CLONE_NEW* bits set).
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 4, K: armSysClone},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpSet, Jt: uint8(denyIdx - (c + 3)), Jf: 0, K: cloneNewMask},
		unix.SockFilter{Code: jmpSet, Jt: 0, Jf: uint8(denyIdx - (c + 4)), K: uint32(unix.CLONE_THREAD)},
		unix.SockFilter{Code: jmpSet, Jt: uint8(allowIdx - (c + 5)), Jf: uint8(denyIdx - (c + 5)), K: uint32(unix.CLONE_VM)},
	)

	// Conditional check for prctl(option, ...): allow only thread naming and
	// anonymous VMA naming used by bionic.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 4, K: armSysPrctl},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 8)), Jf: 0, K: uint32(unix.PR_SET_NAME)},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 9)), Jf: 0, K: uint32(unix.PR_GET_NAME)},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 10)), Jf: uint8(denyIdx - (c + 10)), K: prSetVMA},
	)

	// rseq returns ENOSYS so libc cleanly disables restartable sequences.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: uint8(enosysIdx - (c + 11)), Jf: uint8(denyIdx - (c + 11)), K: armSysRseq},
	)

	// Terminal allow, ENOSYS, and default deny/log returns.
	filter = append(filter,
		unix.SockFilter{Code: retK, K: seccompRetAllow},
		unix.SockFilter{Code: retK, K: seccompRetErrno | uint32(unix.ENOSYS)},
		unix.SockFilter{Code: retK, K: defaultRet},
	)

	return filter
}

// installSeccompFilter attaches the BPF allow-list filter to the calling OS
// thread via prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER). PR_SET_NO_NEW_PRIVS
// must already be set on this thread.
func installSeccompFilter(logOnly bool) error {
	filter := buildSeccompFilter(logOnly)
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	err := unix.Prctl(
		unix.PR_SET_SECCOMP,
		unix.SECCOMP_MODE_FILTER,
		uintptr(unsafe.Pointer(&prog)),
		0,
		0,
	)
	runtime.KeepAlive(filter)
	if err != nil {
		return fmt.Errorf("prctl(PR_SET_SECCOMP): %w", err)
	}
	return nil
}
