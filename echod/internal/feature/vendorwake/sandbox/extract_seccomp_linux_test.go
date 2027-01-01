//go:build linux

package sandbox

import (
	"testing"

	"golang.org/x/sys/unix"
)

func TestExtractSeccompTablesSanity(t *testing.T) {
	// Every logical operation required by the confined Go parser must resolve
	// cleanly in both the ARM64 and 32-bit ARM tables, with no duplicates.
	arm64ByName := make(map[string]uint32, len(extractARM64AllowedSyscalls))
	arm64ByNr := make(map[uint32]string, len(extractARM64AllowedSyscalls))
	for _, sc := range extractARM64AllowedSyscalls {
		if prev, dup := arm64ByName[sc.name]; dup {
			t.Fatalf("duplicate arm64 syscall name %q (%d and %d)", sc.name, prev, sc.nr)
		}
		if prev, dup := arm64ByNr[sc.nr]; dup {
			t.Fatalf("duplicate arm64 syscall nr %d (%q and %q)", sc.nr, prev, sc.name)
		}
		arm64ByName[sc.name] = sc.nr
		arm64ByNr[sc.nr] = sc.name
	}

	armByName := make(map[string]uint32, len(extractARMAllowedSyscalls))
	armByNr := make(map[uint32]string, len(extractARMAllowedSyscalls))
	for _, sc := range extractARMAllowedSyscalls {
		if prev, dup := armByName[sc.name]; dup {
			t.Fatalf("duplicate arm syscall name %q (%d and %d)", sc.name, prev, sc.nr)
		}
		if prev, dup := armByNr[sc.nr]; dup {
			t.Fatalf("duplicate arm syscall nr %d (%q and %q)", sc.nr, prev, sc.name)
		}
		armByName[sc.name] = sc.nr
		armByNr[sc.nr] = sc.name
	}

	// Required logical names present unconditionally on both architectures
	// (mmap/mmap2, mprotect, and tgkill are conditionally filtered in BPF).
	requiredBoth := []string{
		"read", "write", "readv", "writev", "close",
		"munmap", "madvise", "brk",
		"futex",
		"rt_sigaction", "rt_sigprocmask", "rt_sigreturn", "sigaltstack",
		"exit", "exit_group",
		"sched_yield", "sched_getaffinity",
		"nanosleep", "clock_nanosleep", "clock_gettime", "clock_getres",
		"gettid", "getpid",
		"set_tid_address", "set_robust_list", "restart_syscall",
		"epoll_create1", "epoll_ctl", "epoll_pwait", "eventfd2",
		"getrandom",
	}
	for _, name := range requiredBoth {
		if _, ok := arm64ByName[name]; !ok {
			t.Errorf("required syscall %q missing from ARM64 allow-list", name)
		}
		if _, ok := armByName[name]; !ok {
			t.Errorf("required syscall %q missing from ARM allow-list", name)
		}
	}

	// The Go runtime waits with futex_time64 on 32-bit ARM under kernels 5.1 and later (the Show 8
	// 2nd gen on 6.18): without it the child is killed on its first wait.
	if nr, ok := armByName["futex_time64"]; !ok || nr != 422 {
		t.Errorf("ARM allow-list: futex_time64 = %d, %v; want 422", nr, ok)
	}

	// Dangerous or conditionally-filtered syscalls must NEVER appear in either
	// unconditional allow-list.
	deniedNames := []string{
		"open", "openat", "openat2", "creat",
		"socket", "socketpair", "connect", "bind", "listen", "accept",
		"execve", "execveat",
		"fork", "vfork", "clone", "clone3",
		"mmap", "mmap2", "mprotect", "tgkill",
		"ptrace", "process_vm_readv", "process_vm_writev",
		"mount", "umount", "umount2", "pivot_root", "chroot",
		"unshare", "setns",
		"ioctl", "fcntl", "fcntl64", "prctl",
		"bpf", "io_uring_setup", "perf_event_open", "keyctl",
		"pipe", "pipe2", "dup", "dup2", "dup3",
		"kill", "setuid", "setgid", "setresuid", "setresgid",
	}
	for _, name := range deniedNames {
		if nr, ok := arm64ByName[name]; ok {
			t.Errorf("denied syscall %q (nr %d) unexpectedly present in ARM64 allow-list", name, nr)
		}
		if nr, ok := armByName[name]; ok {
			t.Errorf("denied syscall %q (nr %d) unexpectedly present in ARM allow-list", name, nr)
		}
	}
}

func TestExtractSeccompBPFBehavior(t *testing.T) {
	const killAction = seccompRetKillProcess
	const testTGID uint32 = 4242

	t.Run("arm64", func(t *testing.T) {
		prog, err := buildExtractSeccompFilter("arm64", killAction, testTGID)
		if err != nil {
			t.Fatalf("buildExtractSeccompFilter(arm64): %v", err)
		}

		// Wrong arch must be killed even for read.
		if got := evalClassicBPF(t, prog, seccompData{nr: arm64SysRead, arch: auditArchARM}.bytes()); got != killAction {
			t.Fatalf("wrong arch returned 0x%x, want 0x%x", got, killAction)
		}

		// Every unconditionally allowed syscall returns ALLOW.
		for _, sc := range extractARM64AllowedSyscalls {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchAArch64}.bytes())
			if got != seccompRetAllow {
				t.Errorf("arm64 %s (%d): got 0x%x, want ALLOW", sc.name, sc.nr, got)
			}
		}

		// Conditional clone: threads allowed, fork/namespaces/high-bits killed.
		threadFlags := uint64(unix.CLONE_THREAD | unix.CLONE_VM | unix.CLONE_FS | unix.CLONE_FILES | unix.CLONE_SIGHAND)
		if got := evalClassicBPF(t, prog, seccompData{nr: arm64SysClone, arch: auditArchAArch64, args: [6]uint64{threadFlags}}.bytes()); got != seccompRetAllow {
			t.Errorf("arm64 clone(thread) got 0x%x, want ALLOW", got)
		}
		for _, tc := range []struct {
			name  string
			flags uint64
		}{
			{"fork", uint64(unix.SIGCHLD)},
			{"missing_vm", uint64(unix.CLONE_THREAD)},
			{"missing_thread", uint64(unix.CLONE_VM)},
			{"new_net", threadFlags | uint64(unix.CLONE_NEWNET)},
			{"new_ns", threadFlags | uint64(unix.CLONE_NEWNS)},
			{"new_user", threadFlags | uint64(unix.CLONE_NEWUSER)},
			{"new_time", threadFlags | 0x80},
			{"high_bits", threadFlags | (1 << 32)},
		} {
			got := evalClassicBPF(t, prog, seccompData{nr: arm64SysClone, arch: auditArchAArch64, args: [6]uint64{tc.flags}}.bytes())
			if got != killAction {
				t.Errorf("arm64 clone(%s) got 0x%x, want KILL", tc.name, got)
			}
		}

		// Conditional mmap and mprotect: non-exec mappings allowed, PROT_EXEC or high bits killed.
		for _, nr := range []uint32{arm64SysMmap, arm64SysMprotect} {
			for _, prot := range []uint64{unix.PROT_NONE, unix.PROT_READ, unix.PROT_READ | unix.PROT_WRITE} {
				got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchAArch64, args: [6]uint64{0, 4096, prot}}.bytes())
				if got != seccompRetAllow {
					t.Errorf("arm64 nr=%d prot=0x%x got 0x%x, want ALLOW", nr, prot, got)
				}
			}
			for _, prot := range []uint64{
				unix.PROT_EXEC,
				unix.PROT_READ | unix.PROT_EXEC,
				unix.PROT_READ | unix.PROT_WRITE | unix.PROT_EXEC,
				uint64(unix.PROT_READ) | (1 << 32),
			} {
				got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchAArch64, args: [6]uint64{0, 4096, prot}}.bytes())
				if got != killAction {
					t.Errorf("arm64 nr=%d prot=0x%x got 0x%x, want KILL", nr, prot, got)
				}
			}
		}

		// Conditional tgkill: own tgid allowed, other tgids and high bits killed.
		if got := evalClassicBPF(t, prog, seccompData{nr: arm64SysTgkill, arch: auditArchAArch64, args: [6]uint64{uint64(testTGID), uint64(testTGID + 1), uint64(unix.SIGURG)}}.bytes()); got != seccompRetAllow {
			t.Errorf("arm64 tgkill(self) got 0x%x, want ALLOW", got)
		}
		for _, tgid := range []uint64{0, 1, uint64(testTGID + 1), uint64(testTGID) | (1 << 32)} {
			if got := evalClassicBPF(t, prog, seccompData{nr: arm64SysTgkill, arch: auditArchAArch64, args: [6]uint64{tgid, tgid, uint64(unix.SIGKILL)}}.bytes()); got != killAction {
				t.Errorf("arm64 tgkill(tgid=0x%x) got 0x%x, want KILL", tgid, got)
			}
		}

		// Conditional fcntl: F_GETFL and F_SETFL allowed; all others killed.
		for _, cmd := range []uint64{uint64(unix.F_GETFL), uint64(unix.F_SETFL)} {
			got := evalClassicBPF(t, prog, seccompData{nr: arm64SysFcntl, arch: auditArchAArch64, args: [6]uint64{3, cmd}}.bytes())
			if got != seccompRetAllow {
				t.Errorf("arm64 fcntl(cmd=%d) got 0x%x, want ALLOW", cmd, got)
			}
		}
		for _, cmd := range []uint64{uint64(unix.F_DUPFD), uint64(unix.F_DUPFD_CLOEXEC), uint64(unix.F_SETFD), uint64(unix.F_GETFL) | (1 << 32)} {
			got := evalClassicBPF(t, prog, seccompData{nr: arm64SysFcntl, arch: auditArchAArch64, args: [6]uint64{3, cmd}}.bytes())
			if got != killAction {
				t.Errorf("arm64 fcntl(cmd=0x%x) got 0x%x, want KILL", cmd, got)
			}
		}

		// Denied syscalls on ARM64 must be killed.
		deniedARM64 := []struct {
			name string
			nr   uint32
		}{
			{"openat", 56},
			{"socket", 198},
			{"execve", 221},
			{"ptrace", 117},
			{"mount", 40},
			{"chroot", 51},
			{"unshare", 97},
			{"setns", 268},
			{"ioctl", 29},
			{"prctl", 167},
			{"bpf", 280},
			{"clone3", 435},
			{"io_uring_setup", 425},
		}
		for _, sc := range deniedARM64 {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchAArch64}.bytes())
			if got != killAction {
				t.Errorf("arm64 denied %s (%d): got 0x%x, want KILL", sc.name, sc.nr, got)
			}
		}
	})

	t.Run("arm", func(t *testing.T) {
		prog, err := buildExtractSeccompFilter("arm", seccompRetKill, testTGID)
		if err != nil {
			t.Fatalf("buildExtractSeccompFilter(arm): %v", err)
		}

		// Wrong arch must be killed.
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysRead, arch: auditArchAArch64}.bytes()); got != seccompRetKill {
			t.Fatalf("wrong arch returned 0x%x, want KILL", got)
		}

		// Every unconditionally allowed syscall returns ALLOW.
		for _, sc := range extractARMAllowedSyscalls {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchARM}.bytes())
			if got != seccompRetAllow {
				t.Errorf("arm %s (%d): got 0x%x, want ALLOW", sc.name, sc.nr, got)
			}
		}

		// Conditional clone.
		threadFlags := uint64(unix.CLONE_THREAD | unix.CLONE_VM)
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{threadFlags}}.bytes()); got != seccompRetAllow {
			t.Errorf("arm clone(thread) got 0x%x, want ALLOW", got)
		}
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{uint64(unix.SIGCHLD)}}.bytes()); got != seccompRetKill {
			t.Errorf("arm clone(fork) got 0x%x, want KILL", got)
		}
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{threadFlags | uint64(unix.CLONE_NEWNET)}}.bytes()); got != seccompRetKill {
			t.Errorf("arm clone(NEWNET) got 0x%x, want KILL", got)
		}
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysClone, arch: auditArchARM, args: [6]uint64{threadFlags | 0x80}}.bytes()); got != seccompRetKill {
			t.Errorf("arm clone(NEWTIME) got 0x%x, want KILL", got)
		}

		// Conditional mmap2 and mprotect: reject PROT_EXEC.
		for _, nr := range []uint32{armSysMmap2, armSysMprotect} {
			for _, prot := range []uint64{unix.PROT_NONE, unix.PROT_READ, unix.PROT_READ | unix.PROT_WRITE} {
				if got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchARM, args: [6]uint64{0, 4096, prot}}.bytes()); got != seccompRetAllow {
					t.Errorf("arm nr=%d prot=0x%x got 0x%x, want ALLOW", nr, prot, got)
				}
			}
			for _, prot := range []uint64{unix.PROT_EXEC, unix.PROT_READ | unix.PROT_EXEC, unix.PROT_READ | unix.PROT_WRITE | unix.PROT_EXEC} {
				if got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchARM, args: [6]uint64{0, 4096, prot}}.bytes()); got != seccompRetKill {
					t.Errorf("arm nr=%d prot=0x%x got 0x%x, want KILL", nr, prot, got)
				}
			}
		}

		// Conditional tgkill: own tgid only.
		if got := evalClassicBPF(t, prog, seccompData{nr: armSysTgkill, arch: auditArchARM, args: [6]uint64{uint64(testTGID), uint64(testTGID), uint64(unix.SIGURG)}}.bytes()); got != seccompRetAllow {
			t.Errorf("arm tgkill(self) got 0x%x, want ALLOW", got)
		}
		for _, tgid := range []uint64{0, 1, uint64(testTGID + 1)} {
			if got := evalClassicBPF(t, prog, seccompData{nr: armSysTgkill, arch: auditArchARM, args: [6]uint64{tgid, tgid, uint64(unix.SIGKILL)}}.bytes()); got != seccompRetKill {
				t.Errorf("arm tgkill(tgid=%d) got 0x%x, want KILL", tgid, got)
			}
		}

		// Conditional fcntl & fcntl64.
		for _, nr := range []uint32{armSysFcntl, armSysFcntl64} {
			for _, cmd := range []uint64{uint64(unix.F_GETFL), uint64(unix.F_SETFL)} {
				if got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchARM, args: [6]uint64{3, cmd}}.bytes()); got != seccompRetAllow {
					t.Errorf("arm fcntl(nr=%d, cmd=%d) got 0x%x, want ALLOW", nr, cmd, got)
				}
			}
			if got := evalClassicBPF(t, prog, seccompData{nr: nr, arch: auditArchARM, args: [6]uint64{3, uint64(unix.F_DUPFD)}}.bytes()); got != seccompRetKill {
				t.Errorf("arm fcntl(nr=%d, F_DUPFD) got 0x%x, want KILL", nr, got)
			}
		}

		// Denied syscalls on 32-bit ARM must be killed.
		deniedARM := []struct {
			name string
			nr   uint32
		}{
			{"open", armSysOpen},
			{"openat", armSysOpenat},
			{"execve", armSysExecve},
			{"socket", 281},
			{"ptrace", 26},
			{"mount", 21},
			{"chroot", 61},
			{"unshare", 337},
			{"setns", 375},
			{"fork", 2},
			{"vfork", 190},
			{"ioctl", armSysIoctl},
			{"prctl", armSysPrctl},
			{"bpf", 386},
			{"clone3", 435},
			{"io_uring_setup", 425},
		}
		for _, sc := range deniedARM {
			got := evalClassicBPF(t, prog, seccompData{nr: sc.nr, arch: auditArchARM}.bytes())
			if got != seccompRetKill {
				t.Errorf("arm denied %s (%d): got 0x%x, want KILL", sc.name, sc.nr, got)
			}
		}
	})

	t.Run("unsupported_arch", func(t *testing.T) {
		if _, err := buildExtractSeccompFilter("riscv64", seccompRetKill, testTGID); err == nil {
			t.Fatalf("expected error for unsupported architecture")
		}
	})

	t.Run("zero_tgid_rejected", func(t *testing.T) {
		if _, err := buildExtractSeccompFilter("arm64", seccompRetKill, 0); err == nil {
			t.Fatalf("expected error for selfTGID == 0")
		}
	})
}

func TestExtractSeccompKillActionFallback(t *testing.T) {
	origProbe := seccompActionProbe
	t.Cleanup(func() { seccompActionProbe = origProbe })

	seccompActionProbe = func(action uint32) error {
		if action != seccompRetKillProcess {
			t.Errorf("probed 0x%x, want SECCOMP_RET_KILL_PROCESS (0x%x)", action, seccompRetKillProcess)
		}
		return nil
	}
	if got := extractSeccompKillAction(); got != seccompRetKillProcess {
		t.Fatalf("got 0x%x, want SECCOMP_RET_KILL_PROCESS", got)
	}

	seccompActionProbe = func(action uint32) error {
		return unix.EINVAL
	}
	if got := extractSeccompKillAction(); got != seccompRetKill {
		t.Fatalf("got 0x%x, want SECCOMP_RET_KILL fallback", got)
	}
}
