//go:build linux

package sandbox

import (
	"encoding/binary"
	"fmt"
	"strings"
	"testing"

	"golang.org/x/sys/unix"
)

// seccompData mirrors Linux's struct seccomp_data in little-endian layout so
// the test BPF interpreter evaluates the exact offsets the kernel reads.
type seccompData struct {
	nr   uint32
	arch uint32
	ip   uint64
	args [6]uint64
}

func (d seccompData) bytes() [64]byte {
	var b [64]byte
	binary.LittleEndian.PutUint32(b[0:4], d.nr)
	binary.LittleEndian.PutUint32(b[4:8], d.arch)
	binary.LittleEndian.PutUint64(b[8:16], d.ip)
	for i, a := range d.args {
		off := 16 + i*8
		binary.LittleEndian.PutUint64(b[off:off+8], a)
	}
	return b
}

// evalClassicBPF executes the classic BPF instructions used by buildSeccompFilter
// against a serialized struct seccomp_data buffer.
func evalClassicBPF(t *testing.T, prog []unix.SockFilter, data [64]byte) uint32 {
	t.Helper()
	var acc uint32
	for pc := 0; pc < len(prog); {
		ins := prog[pc]
		switch ins.Code {
		case unix.BPF_LD | unix.BPF_W | unix.BPF_ABS:
			if int(ins.K)+4 > len(data) {
				t.Fatalf("BPF pc=%d: out-of-bounds load at offset %d", pc, ins.K)
			}
			acc = binary.LittleEndian.Uint32(data[ins.K : ins.K+4])
			pc++
		case unix.BPF_JMP | unix.BPF_JEQ | unix.BPF_K:
			if acc == ins.K {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_JMP | unix.BPF_JSET | unix.BPF_K:
			if (acc & ins.K) != 0 {
				pc += 1 + int(ins.Jt)
			} else {
				pc += 1 + int(ins.Jf)
			}
		case unix.BPF_RET | unix.BPF_K:
			return ins.K
		default:
			t.Fatalf("BPF pc=%d: unsupported opcode 0x%x", pc, ins.Code)
		}
	}
	t.Fatalf("BPF program fell off end without RET")
	return 0
}

func TestARMSyscallNumbersPinned(t *testing.T) {
	pinned := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"exit", armSysExit, 1},
		{"read", armSysRead, 3},
		{"write", armSysWrite, 4},
		{"open", armSysOpen, 5},
		{"close", armSysClose, 6},
		{"execve", armSysExecve, 11},
		{"lseek", armSysLseek, 19},
		{"getpid", armSysGetpid, 20},
		{"getuid", armSysGetuid, 24},
		{"dup", armSysDup, 41},
		{"brk", armSysBrk, 45},
		{"getgid", armSysGetgid, 47},
		{"geteuid", armSysGeteuid, 49},
		{"getegid", armSysGetegid, 50},
		{"fcntl", armSysFcntl, 55},
		{"getppid", armSysGetppid, 64},
		{"setrlimit", armSysSetrlimit, 75},
		{"gettimeofday", armSysGettimeofday, 78},
		{"munmap", armSysMunmap, 91},
		{"getpriority", armSysGetpriority, 96},
		{"setpriority", armSysSetpriority, 97},
		{"fstat", armSysFstat, 108},
		{"sysinfo", armSysSysinfo, 116},
		{"sigreturn", armSysSigreturn, 119},
		{"clone", armSysClone, 120},
		{"uname", armSysUname, 122},
		{"mprotect", armSysMprotect, 125},
		{"_llseek", armSysLlseek, 140},
		{"readv", armSysReadv, 145},
		{"writev", armSysWritev, 146},
		{"sched_getparam", armSysSchedGetparam, 155},
		{"sched_setscheduler", armSysSchedSetscheduler, 156},
		{"sched_getscheduler", armSysSchedGetscheduler, 157},
		{"sched_yield", armSysSchedYield, 158},
		{"nanosleep", armSysNanosleep, 162},
		{"mremap", armSysMremap, 163},
		{"poll", armSysPoll, 168},
		{"prctl", armSysPrctl, 172},
		{"rt_sigreturn", armSysRtSigreturn, 173},
		{"rt_sigaction", armSysRtSigaction, 174},
		{"rt_sigprocmask", armSysRtSigprocmask, 175},
		{"pread64", armSysPread64, 180},
		{"sigaltstack", armSysSigaltstack, 186},
		{"ugetrlimit", armSysUgetrlimit, 191},
		{"mmap2", armSysMmap2, 192},
		{"stat64", armSysStat64, 195},
		{"lstat64", armSysLstat64, 196},
		{"fstat64", armSysFstat64, 197},
		{"getuid32", armSysGetuid32, 199},
		{"getgid32", armSysGetgid32, 200},
		{"geteuid32", armSysGeteuid32, 201},
		{"getegid32", armSysGetegid32, 202},
		{"getdents64", armSysGetdents64, 217},
		{"madvise", armSysMadvise, 220},
		{"fcntl64", armSysFcntl64, 221},
		{"gettid", armSysGettid, 224},
		{"futex", armSysFutex, 240},
		{"futex_time64", armSysFutexTime64, 422},
		{"sched_setaffinity", armSysSchedSetaffinity, 241},
		{"sched_getaffinity", armSysSchedGetaffinity, 242},
		{"exit_group", armSysExitGroup, 248},
		{"epoll_ctl", armSysEpollCtl, 251},
		{"epoll_wait", armSysEpollWait, 252},
		{"set_tid_address", armSysSetTidAddress, 256},
		{"clock_gettime", armSysClockGettime, 263},
		{"clock_getres", armSysClockGetres, 264},
		{"clock_nanosleep", armSysClockNanosleep, 265},
		{"fstatfs64", armSysFstatfs64, 267},
		{"getcwd", armSysGetcwd, 183},
		{"tgkill", armSysTgkill, 268},
		{"openat", armSysOpenat, 322},
		{"fstatat64", armSysFstatat64, 327},
		{"readlinkat", armSysReadlinkat, 332},
		{"faccessat", armSysFaccessat, 334},
		{"ppoll", armSysPpoll, 336},
		{"set_robust_list", armSysSetRobustList, 338},
		{"epoll_pwait", armSysEpollPwait, 346},
		{"eventfd2", armSysEventfd2, 356},
		{"epoll_create1", armSysEpollCreate1, 357},
		{"dup3", armSysDup3, 358},
		{"pipe2", armSysPipe2, 359},
		{"prlimit64", armSysPrlimit64, 369},
		{"getrandom", armSysGetrandom, 384},
		{"membarrier", armSysMembarrier, 389},
		{"statx", armSysStatx, 397},
		{"rseq", armSysRseq, 398},
		{"__ARM_NR_cacheflush", armSysCacheflush, 0x0f0002},
		{"__ARM_NR_set_tls", armSysSetTLS, 0x0f0005},
	}

	for _, tc := range pinned {
		if tc.got != tc.want {
			t.Errorf("ARM EABI %s = %d (0x%x), want %d (0x%x)", tc.name, tc.got, tc.got, tc.want, tc.want)
		}
	}
}

func TestSeccompFilterBehavior(t *testing.T) {
	prog := buildSeccompFilter(false)
	wantEPERM := seccompRetErrno | uint32(unix.EPERM)
	wantENOSYS := seccompRetErrno | uint32(unix.ENOSYS)

	// 1. Wrong architecture must return SECCOMP_RET_KILL even for benign syscalls.
	for _, tc := range []struct {
		name string
		arch uint32
	}{
		{"x86_64", 0xc000003e},
		{"aarch64", 0xc00000b7},
		{"zero", 0},
	} {
		t.Run("wrong_arch_"+tc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: armSysRead, arch: tc.arch}.bytes())
			if got != seccompRetKill {
				t.Fatalf("arch 0x%x returned 0x%x, want KILL (0x%x)", tc.arch, got, seccompRetKill)
			}
		})
	}

	// 2. Every syscall in armAllowedSyscalls must return SECCOMP_RET_ALLOW,
	// including ARM private __ARM_NR_cacheflush and __ARM_NR_set_tls.
	for _, sc := range armAllowedSyscalls {
		t.Run("allow_"+sc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchARM}.bytes())
			if got != seccompRetAllow {
				t.Fatalf("syscall %s (%d) returned 0x%x, want ALLOW (0x%x)", sc.name, sc.nr, got, seccompRetAllow)
			}
		})
	}

	// 3. clone: allow only pthread creation (CLONE_THREAD and CLONE_VM set, no CLONE_NEW*).
	t.Run("clone_pthread_allowed", func(t *testing.T) {
		threadFlags := uint64(unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND | unix.CLONE_THREAD)
		d := seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{threadFlags}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("pthread clone returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})

	for _, tc := range []struct {
		name  string
		flags uint64
	}{
		{"sigchld_fork", uint64(unix.SIGCHLD)},
		{"vm_without_thread", uint64(unix.CLONE_VM)},
		{"thread_without_vm", uint64(unix.CLONE_THREAD)},
		{"thread_with_NEWNS", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWNS)},
		{"thread_with_NEWCGROUP", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWCGROUP)},
		{"thread_with_NEWUTS", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWUTS)},
		{"thread_with_NEWIPC", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWIPC)},
		{"thread_with_NEWUSER", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWUSER)},
		{"thread_with_NEWPID", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWPID)},
		{"thread_with_NEWNET", uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_NEWNET)},
		{"thread_with_NEWTIME", uint64(unix.CLONE_THREAD | unix.CLONE_VM | 0x80)},
	} {
		t.Run("clone_deny_"+tc.name, func(t *testing.T) {
			d := seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{tc.flags}}
			if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
				t.Fatalf("clone(%s) returned 0x%x, want ERRNO|EPERM (0x%x)", tc.name, got, wantEPERM)
			}
		})
	}

	// 4. prctl: allow PR_SET_NAME, PR_GET_NAME, and PR_SET_VMA; deny others.
	for _, tc := range []struct {
		name   string
		option uint64
		want   uint32
	}{
		{"PR_SET_NAME", uint64(unix.PR_SET_NAME), seccompRetAllow},
		{"PR_GET_NAME", uint64(unix.PR_GET_NAME), seccompRetAllow},
		{"PR_SET_VMA", uint64(prSetVMA), seccompRetAllow},
		{"PR_SET_DUMPABLE", uint64(unix.PR_SET_DUMPABLE), wantEPERM},
		{"PR_SET_SECCOMP", uint64(unix.PR_SET_SECCOMP), wantEPERM},
		{"PR_SET_PDEATHSIG", uint64(unix.PR_SET_PDEATHSIG), wantEPERM},
	} {
		t.Run("prctl_"+tc.name, func(t *testing.T) {
			d := seccompData{nr: armSysPrctl, arch: auditArchARM, args: [6]uint64{tc.option}}
			if got := evalClassicBPF(t, prog, d.bytes()); got != tc.want {
				t.Fatalf("prctl(%s) returned 0x%x, want 0x%x", tc.name, got, tc.want)
			}
		})
	}

	// 5. prlimit64(pid, resource, new_limit, old_limit): allow read-only
	// queries (new_limit == NULL) and self RLIMIT_AS updates (pid == 0 &&
	// resource == RLIMIT_AS); deny other resources or other pids.
	t.Run("prlimit64_readonly_allowed", func(t *testing.T) {
		d := seccompData{
			nr:   armSysPrlimit64,
			arch: auditArchARM,
			args: [6]uint64{0, uint64(unix.RLIMIT_STACK), 0, 0x1000},
		}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("prlimit64(new_limit=NULL) returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})
	t.Run("prlimit64_self_rlimit_as_allowed", func(t *testing.T) {
		d := seccompData{
			nr:   armSysPrlimit64,
			arch: auditArchARM,
			args: [6]uint64{0, uint64(armRlimitAS), 0x2000, 0},
		}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("prlimit64(self, RLIMIT_AS) returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})
	t.Run("prlimit64_other_pid_rlimit_as_denied", func(t *testing.T) {
		d := seccompData{
			nr:   armSysPrlimit64,
			arch: auditArchARM,
			args: [6]uint64{1234, uint64(armRlimitAS), 0x2000, 0},
		}
		if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
			t.Fatalf("prlimit64(pid=1234, RLIMIT_AS) returned 0x%x, want ERRNO|EPERM (0x%x)", got, wantEPERM)
		}
	})
	t.Run("prlimit64_nonnull_other_resource_denied", func(t *testing.T) {
		d := seccompData{
			nr:   armSysPrlimit64,
			arch: auditArchARM,
			args: [6]uint64{0, uint64(unix.RLIMIT_NOFILE), 0x2000, 0},
		}
		if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
			t.Fatalf("prlimit64(RLIMIT_NOFILE, new_limit!=NULL) returned 0x%x, want ERRNO|EPERM (0x%x)", got, wantEPERM)
		}
	})

	// 5b. setrlimit(resource, rlim): allow RLIMIT_AS only; deny other resources.
	t.Run("setrlimit_rlimit_as_allowed", func(t *testing.T) {
		d := seccompData{
			nr:   armSysSetrlimit,
			arch: auditArchARM,
			args: [6]uint64{uint64(armRlimitAS), 0x2000},
		}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("setrlimit(RLIMIT_AS) returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
		}
	})
	for _, tc := range []struct {
		name string
		res  uint64
	}{
		{"RLIMIT_NOFILE", uint64(unix.RLIMIT_NOFILE)},
		{"RLIMIT_NPROC", uint64(unix.RLIMIT_NPROC)},
		{"RLIMIT_FSIZE", uint64(unix.RLIMIT_FSIZE)},
		{"RLIMIT_CORE", uint64(unix.RLIMIT_CORE)},
	} {
		t.Run("setrlimit_deny_"+tc.name, func(t *testing.T) {
			d := seccompData{
				nr:   armSysSetrlimit,
				arch: auditArchARM,
				args: [6]uint64{tc.res, 0x2000},
			}
			if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
				t.Fatalf("setrlimit(%s) returned 0x%x, want ERRNO|EPERM (0x%x)", tc.name, got, wantEPERM)
			}
		})
	}

	// 6. rseq returns ENOSYS so libc cleanly disables it.
	t.Run("rseq_enosys", func(t *testing.T) {
		got := evalClassicBPF(t, prog, seccompData{nr: armSysRseq, arch: auditArchARM}.bytes())
		if got != wantENOSYS {
			t.Fatalf("rseq returned 0x%x, want ERRNO|ENOSYS (0x%x)", got, wantENOSYS)
		}
	})

	// 6b. ioctl is allowed only for RNDGETENTCNT (bionic's startup probe).
	t.Run("ioctl_rndgetentcnt_allow", func(t *testing.T) {
		d := seccompData{nr: armSysIoctl, arch: auditArchARM, args: [6]uint64{0, 0x80045200}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("ioctl(RNDGETENTCNT) returned 0x%x, want ALLOW", got)
		}
	})
	for _, cmd := range []uint64{0x5401 /* TCGETS */, 0x40045201 /* RNDADDTOENTCNT */, 0x80045201, 0x5452 /* FIONBIO-ish */} {
		t.Run(fmt.Sprintf("ioctl_deny_%#x", cmd), func(t *testing.T) {
			d := seccompData{nr: armSysIoctl, arch: auditArchARM, args: [6]uint64{0, cmd}}
			if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
				t.Fatalf("ioctl(%#x) returned 0x%x, want ERRNO|EPERM", cmd, got)
			}
		})
	}

	// 6c. personality: only the 0xffffffff query and PER_LINUX32 (alone or with ADDR_LIMIT_32BIT) are allowed.
	t.Run("personality_query_allow", func(t *testing.T) {
		d := seccompData{nr: 136, arch: auditArchARM, args: [6]uint64{0xffffffff}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("personality(0xffffffff) returned 0x%x, want ALLOW", got)
		}
	})
	t.Run("personality_linux32_allow", func(t *testing.T) {
		d := seccompData{nr: 136, arch: auditArchARM, args: [6]uint64{8}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("personality(PER_LINUX32) returned 0x%x, want ALLOW", got)
		}
	})
	t.Run("personality_linux32_addr_limit_allow", func(t *testing.T) {
		// A 32-bit kernel (Dot 2) starts processes with ADDR_LIMIT_32BIT, which the linker keeps.
		d := seccompData{nr: 136, arch: auditArchARM, args: [6]uint64{0x0800008}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != seccompRetAllow {
			t.Fatalf("personality(ADDR_LIMIT_32BIT|PER_LINUX32) returned 0x%x, want ALLOW", got)
		}
	})
	for _, v := range []uint64{0x0800000, 0x0c00008 /* + READ_IMPLIES_EXEC */, 0x0840008 /* + ADDR_NO_RANDOMIZE */, 0} {
		t.Run(fmt.Sprintf("personality_deny_%#x", v), func(t *testing.T) {
			d := seccompData{nr: 136, arch: auditArchARM, args: [6]uint64{v}}
			if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
				t.Fatalf("personality(%#x) returned 0x%x, want EPERM", v, got)
			}
		})
	}
	t.Run("personality_set_deny", func(t *testing.T) {
		d := seccompData{nr: 136, arch: auditArchARM, args: [6]uint64{0x0400000}}
		if got := evalClassicBPF(t, prog, d.bytes()); got != wantEPERM {
			t.Fatalf("personality(set) returned 0x%x, want EPERM", got)
		}
	})

	// 7. Unlisted syscalls must default to SECCOMP_RET_ERRNO|EPERM.
	denied := []struct {
		name string
		nr   uint32
	}{
		{"fork", 2},
		{"mount", 21},
		{"ptrace", 26},
		{"ioctl", 54},
		{"chroot", 61},
		{"syslog", 103},
		{"vfork", 190},
		{"pivot_root", 218},
		{"socket", 281},
		{"connect", 283},
		{"sendto", 290},
		{"recvfrom", 292},
		{"semget", 299},
		{"msgget", 303},
		{"shmget", 307},
		{"keyctl", 311},
		{"unshare", 337},
		{"kexec_load", 347},
		{"perf_event_open", 364},
		{"setns", 375},
		{"bpf", 386},
		{"userfaultfd", 388},
		{"kexec_file_load", 401},
		{"io_uring_setup", 425},
		{"io_uring_enter", 426},
		{"clone3", 435},
		{"unknown_999", 999},
	}
	for _, sc := range denied {
		t.Run("deny_"+sc.name, func(t *testing.T) {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchARM}.bytes())
			if got != wantEPERM {
				t.Fatalf("syscall %s (%d) returned 0x%x, want ERRNO|EPERM (0x%x)", sc.name, sc.nr, got, wantEPERM)
			}
		})
	}
}

func TestSeccompFilterLogMode(t *testing.T) {
	prog := buildSeccompFilter(true)

	// Wrong arch still returns KILL even in debug log mode.
	if got := evalClassicBPF(t, prog, seccompData{nr: armSysRead, arch: 0xc000003e}.bytes()); got != seccompRetKill {
		t.Fatalf("wrong arch in log mode returned 0x%x, want KILL (0x%x)", got, seccompRetKill)
	}
	// Allowed syscalls still return ALLOW.
	if got := evalClassicBPF(t, prog, seccompData{nr: armSysRead, arch: auditArchARM}.bytes()); got != seccompRetAllow {
		t.Fatalf("read in log mode returned 0x%x, want ALLOW (0x%x)", got, seccompRetAllow)
	}
	// Disallowed syscalls return SECCOMP_RET_LOG instead of ERRNO|EPERM.
	for _, nr := range []uint32{2 /* fork */, 54 /* ioctl */, 281 /* socket */, 425 /* io_uring_setup */} {
		if got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchARM}.bytes()); got != seccompRetLog {
			t.Fatalf("syscall %d in log mode returned 0x%x, want LOG (0x%x)", nr, got, seccompRetLog)
		}
	}
}

func TestSeccompLogModeRefusedWhenUnsupported(t *testing.T) {
	origProbe := seccompActionProbe
	t.Cleanup(func() { seccompActionProbe = origProbe })

	for _, probeErr := range []error{unix.EINVAL, unix.ENOSYS, unix.EOPNOTSUPP} {
		var probedAction uint32
		seccompActionProbe = func(action uint32) error {
			probedAction = action
			return probeErr
		}

		err := installSeccompFilter(true)
		if err == nil {
			t.Fatalf("installSeccompFilter(true) succeeded when probe returned %v, want error", probeErr)
		}
		if probedAction != seccompRetLog {
			t.Errorf("probe called with action 0x%x, want SECCOMP_RET_LOG (0x%x)", probedAction, seccompRetLog)
		}
		for _, want := range []string{"SECCOMP_RET_LOG", "4.14", "strace"} {
			if !strings.Contains(err.Error(), want) {
				t.Errorf("error %q missing %q", err.Error(), want)
			}
		}
	}

	seccompActionProbe = func(action uint32) error {
		if action != seccompRetLog {
			t.Errorf("probe called with action 0x%x, want SECCOMP_RET_LOG (0x%x)", action, seccompRetLog)
		}
		return nil
	}
	if err := CheckSeccompLogAvailable(); err != nil {
		t.Fatalf("CheckSeccompLogAvailable() = %v when probe succeeded, want nil", err)
	}
}
