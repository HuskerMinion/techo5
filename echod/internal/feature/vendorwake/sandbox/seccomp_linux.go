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
	// auditArchARM is AUDIT_ARCH_ARM from linux/audit.h: EM_ARM (40) | __AUDIT_ARCH_LE (0x40000000).
	// The helper binary is always 32-bit ARM EABI, even on the 64-bit kernels of Dot 3 and Input.
	auditArchARM uint32 = 0x40000028

	seccompDataNrOff   uint32 = 0  // offsetof(struct seccomp_data, nr)
	seccompDataArchOff uint32 = 4  // offsetof(struct seccomp_data, arch)
	seccompDataArg0Lo  uint32 = 16 // offsetof(struct seccomp_data, args[0]) on little-endian ARM
	seccompDataArg1Lo  uint32 = 24 // offsetof(struct seccomp_data, args[1]) on little-endian ARM
	seccompDataArg2Lo  uint32 = 32 // offsetof(struct seccomp_data, args[2]) on little-endian ARM

	// armRlimitAS is RLIMIT_AS from linux/resource.h (asm-generic: 9).
	armRlimitAS uint32 = 9

	// seccompGetActionAvail is SECCOMP_GET_ACTION_AVAIL from linux/seccomp.h
	// (Linux 4.14+). Older kernels return EINVAL or ENOSYS.
	seccompGetActionAvail uintptr = 2

	// SECCOMP_RET_KILL (0x00000000) is supported on every Linux kernel since 3.5,
	// including the 3.18/4.4/4.9 Amazon kernels that predate SECCOMP_RET_KILL_PROCESS.
	seccompRetKill  uint32 = 0x00000000
	seccompRetErrno uint32 = 0x00050000
	seccompRetLog   uint32 = 0x7ffc0000
	seccompRetAllow uint32 = 0x7fff0000

	// cloneNewMask covers every CLONE_NEW* namespace flag valid in clone(2):
	// CLONE_NEWTIME (0x80), CLONE_NEWNS (0x20000), CLONE_NEWCGROUP (0x2000000),
	// CLONE_NEWUTS (0x4000000), CLONE_NEWIPC (0x8000000), CLONE_NEWUSER (0x10000000),
	// CLONE_NEWPID (0x20000000), CLONE_NEWNET (0x40000000).
	cloneNewMask uint32 = 0x7e020080

	// armIoctlRndGetEntCnt is RNDGETENTCNT, _IOR('R', 0x00, int).
	armIoctlRndGetEntCnt uint32 = 0x80045200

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

	// File, pipe, and descriptor I/O (fds 0-2, event loops, read-only files under /system).
	armSysRead         uint32 = 3
	armSysWrite        uint32 = 4
	armSysOpen         uint32 = 5
	armSysClose        uint32 = 6
	armSysLseek        uint32 = 19
	armSysDup          uint32 = 41
	armSysFcntl        uint32 = 55
	armSysFstat        uint32 = 108
	armSysLlseek       uint32 = 140
	armSysReadv        uint32 = 145
	armSysWritev       uint32 = 146
	armSysPoll         uint32 = 168
	armSysPread64      uint32 = 180
	armSysStat64       uint32 = 195
	armSysLstat64      uint32 = 196
	armSysFstat64      uint32 = 197
	armSysGetdents64   uint32 = 217
	armSysFcntl64      uint32 = 221
	armSysEpollCtl     uint32 = 251
	armSysEpollWait    uint32 = 252
	armSysFstatfs64    uint32 = 267
	armSysGetcwd       uint32 = 183
	armSysOpenat       uint32 = 322
	armSysFstatat64    uint32 = 327
	armSysReadlinkat   uint32 = 332
	armSysFaccessat    uint32 = 334
	armSysPpoll        uint32 = 336
	armSysEpollPwait   uint32 = 346
	armSysEventfd2     uint32 = 356
	armSysEpollCreate1 uint32 = 357
	armSysDup3         uint32 = 358
	armSysPipe2        uint32 = 359
	armSysStatx        uint32 = 397

	// Memory management (dlopen, linker, allocator, worker stacks).
	armSysBrk        uint32 = 45
	armSysMunmap     uint32 = 91
	armSysMprotect   uint32 = 125
	armSysMremap     uint32 = 163
	armSysMmap2      uint32 = 192
	armSysMadvise    uint32 = 220
	armSysMembarrier uint32 = 389

	// Synchronization, scheduling, priority, and thread creation.
	armSysGetpriority       uint32 = 96
	armSysSetpriority       uint32 = 97
	armSysClone             uint32 = 120
	armSysSchedGetparam     uint32 = 155
	armSysSchedSetscheduler uint32 = 156
	armSysSchedGetscheduler uint32 = 157
	armSysSchedYield        uint32 = 158
	armSysFutex             uint32 = 240
	// futex_time64: Go on 32-bit ARM uses it in place of futex on kernels 5.1 and later (the
	// Show 8 2nd gen's 6.18 kernel runs 32-bit userspace), from runtime/os_linux32.go.
	armSysFutexTime64      uint32 = 422
	armSysSchedSetaffinity uint32 = 241
	armSysSchedGetaffinity uint32 = 242
	armSysRseq             uint32 = 398
	armSysIoctl            uint32 = 54
	armSysPersonality      uint32 = 136

	// personality values the unit's linker sets (see the filter): PER_LINUX32, and the flag a 32-bit
	// ARM kernel gives every process.
	perLinux32     uint32 = 0x0008
	addrLimit32bit uint32 = 0x0800000

	// System and resource limit queries and self RLIMIT_AS lowering.
	armSysSetrlimit  uint32 = 75
	armSysSysinfo    uint32 = 116
	armSysUname      uint32 = 122
	armSysUgetrlimit uint32 = 191
	armSysPrlimit64  uint32 = 369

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
// below for clone, prctl, and read-only prlimit64) returns
// SECCOMP_RET_ERRNO|EPERM by default, including fork, vfork, clone3, ioctl (except RNDGETENTCNT),
// socket*, mount*, ptrace, keyctl, bpf, perf_event_open, io_uring_*,
// userfaultfd, syslog, SysV IPC, kexec_file_load, and personality (except the query and PER_LINUX32).
var armAllowedSyscalls = []armSyscallEntry{
	// Process lifecycle and single execve into /pryon_stream right after the
	// filter is installed inside the read-only chroot with NO_NEW_PRIVS.
	{"exit", armSysExit},
	{"execve", armSysExecve},
	{"exit_group", armSysExitGroup},
	{"set_tid_address", armSysSetTidAddress},
	{"tgkill", armSysTgkill},
	{"set_robust_list", armSysSetRobustList},

	// Pipe, descriptor, event-loop, and read-only /system file I/O (linker,
	// dlopen, model loading, and internal worker signaling).
	{"read", armSysRead},
	{"write", armSysWrite},
	{"open", armSysOpen},
	{"close", armSysClose},
	{"lseek", armSysLseek},
	{"dup", armSysDup}, // duplicate already-open fds (bounded by RLIMIT_NOFILE)
	{"fcntl", armSysFcntl},
	{"fstat", armSysFstat},
	{"_llseek", armSysLlseek},
	{"readv", armSysReadv},
	{"writev", armSysWritev},
	{"poll", armSysPoll}, // wait on already-open pipes/eventfds
	{"pread64", armSysPread64},
	{"stat64", armSysStat64},
	{"lstat64", armSysLstat64},
	{"fstat64", armSysFstat64},
	{"getdents64", armSysGetdents64},
	{"fcntl64", armSysFcntl64},      // 32-bit ARM large-file fcntl (F_GETFL/F_SETFL/F_DUPFD_CLOEXEC)
	{"epoll_ctl", armSysEpollCtl},   // manage helper-private epoll instance
	{"epoll_wait", armSysEpollWait}, // wait on helper-private epoll instance
	{"getcwd", armSysGetcwd},        // boost::filesystem::current_path while loading the model set (cwd is the empty read-only root)
	{"fstatfs64", armSysFstatfs64},  // read-only filesystem metadata on an open fd
	{"openat", armSysOpenat},
	{"fstatat64", armSysFstatat64},
	{"readlinkat", armSysReadlinkat},
	{"faccessat", armSysFaccessat},
	{"ppoll", armSysPpoll},                // poll with signal mask on already-open fds
	{"epoll_pwait", armSysEpollPwait},     // epoll_wait with signal mask
	{"eventfd2", armSysEventfd2},          // in-process thread wakeup primitive (bounded by RLIMIT_NOFILE)
	{"epoll_create1", armSysEpollCreate1}, // create in-process epoll fd (bounded by RLIMIT_NOFILE)
	{"dup3", armSysDup3},                  // duplicate already-open fd with flags (bounded by RLIMIT_NOFILE)
	{"pipe2", armSysPipe2},                // in-process thread signaling pipe (bounded by RLIMIT_NOFILE)
	{"statx", armSysStatx},

	// Memory management for the bionic linker, allocator, and Pryon model maps.
	{"brk", armSysBrk},
	{"munmap", armSysMunmap},
	{"mprotect", armSysMprotect},
	{"mremap", armSysMremap},
	{"mmap2", armSysMmap2},
	{"madvise", armSysMadvise},
	{"membarrier", armSysMembarrier},

	// Synchronization, scheduler hints, and thread priority. Unprivileged
	// processes without CAP_SYS_NICE cannot raise priority or switch to
	// real-time scheduling classes, so setpriority/sched_setscheduler/
	// sched_setaffinity cannot escape the nice 10 ceiling.
	{"getpriority", armSysGetpriority},
	{"setpriority", armSysSetpriority},
	{"sched_getparam", armSysSchedGetparam},
	{"sched_setscheduler", armSysSchedSetscheduler},
	{"sched_getscheduler", armSysSchedGetscheduler},
	{"sched_yield", armSysSchedYield},
	{"futex", armSysFutex},
	{"futex_time64", armSysFutexTime64}, // Go before the exec on kernels 5.1 and later
	{"sched_setaffinity", armSysSchedSetaffinity},
	{"sched_getaffinity", armSysSchedGetaffinity},

	// Read-only system and resource limit queries used by bionic and C++ runtimes.
	{"sysinfo", armSysSysinfo},
	{"uname", armSysUname},
	{"ugetrlimit", armSysUgetrlimit},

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
//  5. For prlimit64(pid, resource, new_limit, old_limit), allow read-only
//     queries (args[2] == NULL) and self RLIMIT_AS updates (args[0] == 0 and
//     args[1] == RLIMIT_AS). For setrlimit(resource, rlim), allow RLIMIT_AS
//     only. pryon_stream uses this before dlopen to apply -A <bytes> (lowering
//     both soft and hard RLIMIT_AS); because the helper runs unprivileged with
//     NO_NEW_PRIVS and no CAP_SYS_RESOURCE, the kernel forbids raising the
//     hard limit back up afterward.
//  6. For rseq, return SECCOMP_RET_ERRNO|ENOSYS so libc cleanly disables it.
//  7. Default to SECCOMP_RET_ERRNO|EPERM (or SECCOMP_RET_LOG when logOnly is
//     true for the root-only vendorwake-exec test debug mode on Linux 4.14+).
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
	//   [0..2]            arch check + KILL
	//   [3]               load syscall nr
	//   [4..4+nAllowed-1] unconditional allow checks -> jump to allowIdx
	//   [c+0..c+4]        clone check (CLONE_THREAD && CLONE_VM && !CLONE_NEW*)
	//   [c+5..c+9]        prctl check (PR_SET_NAME / PR_GET_NAME / PR_SET_VMA)
	//   [c+10..c+16]      prlimit64 check (new_limit == NULL || (pid == 0 && resource == RLIMIT_AS))
	//   [c+17..c+19]      setrlimit check (resource == RLIMIT_AS)
	//   [c+20]            rseq -> enosysIdx, else denyIdx
	//   [c+21]            RET ALLOW
	//   [c+22]            RET ERRNO|ENOSYS
	//   [c+23]            RET defaultRet (ERRNO|EPERM or LOG)
	c := 4 + nAllowed
	allowIdx := c + 29
	enosysIdx := c + 30
	denyIdx := c + 31

	if allowIdx-5 > 255 {
		panic("seccomp allow-list exceeds classic BPF 8-bit jump offset")
	}

	filter := make([]unix.SockFilter, 0, c+32)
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

	// Conditional check for prlimit64(pid, resource, new_limit, old_limit):
	// allow read-only queries (new_limit == NULL) and self RLIMIT_AS updates
	// (pid == 0 && resource == RLIMIT_AS) so pryon_stream can lower RLIMIT_AS
	// before dlopen; the kernel blocks unprivileged hard-limit increases.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 6, K: armSysPrlimit64},
		unix.SockFilter{Code: ldW, K: seccompDataArg2Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 13)), Jf: 0, K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (c + 15)), K: 0},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 17)), Jf: uint8(denyIdx - (c + 17)), K: armRlimitAS},
	)

	// Conditional check for setrlimit(resource, rlim): allow RLIMIT_AS only.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysSetrlimit},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 20)), Jf: uint8(denyIdx - (c + 20)), K: armRlimitAS},
	)

	// rseq returns ENOSYS so libc cleanly disables restartable sequences.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: uint8(enosysIdx - (c + 21)), Jf: 0, K: armSysRseq},
	)

	// ioctl: allow only RNDGETENTCNT (read the entropy count). The unit's bionic
	// libc issues it at startup; with EPERM the helper is SIGKILLed before main
	// on the Dot 3 (found by bisecting with a hello helper). It is a read-only
	// query on an fd the helper already holds; every other ioctl stays denied.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: 2, K: armSysIoctl},
		unix.SockFilter{Code: ldW, K: seccompDataArg1Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 24)), Jf: uint8(denyIdx - (c + 24)), K: armIoctlRndGetEntCnt},
	)

	// personality: allow only the query personality(0xffffffff) and PER_LINUX32,
	// which the unit's bionic linker sets at startup, keeping the flags it already
	// has ("error getting old personality value" / "error setting PER_LINUX32
	// personality" and abort when refused). On a 64-bit kernel that is 0x8; a
	// 32-bit kernel (Dot 2, Echo 2: 3.18 armv7l) starts every process with
	// ADDR_LIMIT_32BIT, so there it is 0x00800008 (Dot 2, 2026-12-14). Both leave
	// a 32-bit process as it is; every other persona stays denied.
	filter = append(filter,
		unix.SockFilter{Code: jmpEQ, Jt: 0, Jf: uint8(denyIdx - (c + 25)), K: armSysPersonality},
		unix.SockFilter{Code: ldW, K: seccompDataArg0Lo},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 27)), Jf: 0, K: 0xffffffff},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 28)), Jf: 0, K: perLinux32},
		unix.SockFilter{Code: jmpEQ, Jt: uint8(allowIdx - (c + 29)), Jf: uint8(denyIdx - (c + 29)), K: addrLimit32bit | perLinux32},
	)

	// Terminal allow, ENOSYS, and default deny/log returns.
	filter = append(filter,
		unix.SockFilter{Code: retK, K: seccompRetAllow},
		unix.SockFilter{Code: retK, K: seccompRetErrno | uint32(unix.ENOSYS)},
		unix.SockFilter{Code: retK, K: defaultRet},
	)

	return filter
}

// seccompActionProbe checks whether the running kernel supports a seccomp
// return action via seccomp(SECCOMP_GET_ACTION_AVAIL, 0, &action). Overridable
// in unit tests.
var seccompActionProbe = probeSeccompActionAvail

func probeSeccompActionAvail(action uint32) error {
	act := action
	_, _, errno := unix.Syscall(
		unix.SYS_SECCOMP,
		seccompGetActionAvail,
		0,
		uintptr(unsafe.Pointer(&act)),
	)
	runtime.KeepAlive(&act)
	if errno != 0 {
		return errno
	}
	return nil
}

// CheckSeccompLogAvailable refuses SECCOMP_RET_LOG debug mode on kernels older
// than 4.14 (such as the Dots' 3.18/4.4/4.9 kernels), where an unknown action
// is silently treated as SECCOMP_RET_KILL.
func CheckSeccompLogAvailable() error {
	if err := seccompActionProbe(seccompRetLog); err != nil {
		return fmt.Errorf("seccomp log-only mode (SECCOMP_RET_LOG) is not supported by this kernel (%w); requires Linux 4.14+; use strace for syscall discovery on older kernels", err)
	}
	return nil
}

// installSeccompFilter attaches the BPF allow-list filter to the calling OS
// thread via prctl(PR_SET_SECCOMP, SECCOMP_MODE_FILTER). PR_SET_NO_NEW_PRIVS
// must already be set on this thread.
func installSeccompFilter(logOnly bool) error {
	if logOnly {
		if err := CheckSeccompLogAvailable(); err != nil {
			return err
		}
	}
	filter := buildSeccompFilter(logOnly)
	prog := unix.SockFprog{
		Len:    uint16(len(filter)),
		Filter: &filter[0],
	}
	// syscall.Syscall, not unix.Prctl: the compiler keeps what a pointer turned uintptr points at where
	// it is for the call (unsafe.Pointer rule 4), which a plain function taking a uintptr does not.
	var err error
	if _, _, errno := syscall.Syscall(syscall.SYS_PRCTL, unix.PR_SET_SECCOMP, unix.SECCOMP_MODE_FILTER,
		uintptr(unsafe.Pointer(&prog))); errno != 0 {
		err = errno
	}
	runtime.KeepAlive(filter)
	if err != nil {
		return fmt.Errorf("prctl(PR_SET_SECCOMP): %w", err)
	}
	return nil
}
