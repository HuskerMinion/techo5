//go:build linux && arm64

package sandbox

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestExtractARM64SyscallNumbersMatchUnix verifies on GOARCH=arm64 that every
// hard-coded ARM64 syscall number in extract_seccomp_linux.go matches
// golang.org/x/sys/unix.
func TestExtractARM64SyscallNumbersMatchUnix(t *testing.T) {
	checks := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"eventfd2", arm64SysEventfd2, unix.SYS_EVENTFD2},
		{"epoll_create1", arm64SysEpollCreate1, unix.SYS_EPOLL_CREATE1},
		{"epoll_ctl", arm64SysEpollCtl, unix.SYS_EPOLL_CTL},
		{"epoll_pwait", arm64SysEpollPwait, unix.SYS_EPOLL_PWAIT},
		{"fcntl", arm64SysFcntl, unix.SYS_FCNTL},
		{"close", arm64SysClose, unix.SYS_CLOSE},
		{"read", arm64SysRead, unix.SYS_READ},
		{"write", arm64SysWrite, unix.SYS_WRITE},
		{"readv", arm64SysReadv, unix.SYS_READV},
		{"writev", arm64SysWritev, unix.SYS_WRITEV},
		{"exit", arm64SysExit, unix.SYS_EXIT},
		{"exit_group", arm64SysExitGroup, unix.SYS_EXIT_GROUP},
		{"set_tid_address", arm64SysSetTidAddress, unix.SYS_SET_TID_ADDRESS},
		{"futex", arm64SysFutex, unix.SYS_FUTEX},
		{"set_robust_list", arm64SysSetRobustList, unix.SYS_SET_ROBUST_LIST},
		{"nanosleep", arm64SysNanosleep, unix.SYS_NANOSLEEP},
		{"clock_gettime", arm64SysClockGettime, unix.SYS_CLOCK_GETTIME},
		{"clock_getres", arm64SysClockGetres, unix.SYS_CLOCK_GETRES},
		{"clock_nanosleep", arm64SysClockNanosleep, unix.SYS_CLOCK_NANOSLEEP},
		{"sched_getaffinity", arm64SysSchedGetaffinity, unix.SYS_SCHED_GETAFFINITY},
		{"sched_yield", arm64SysSchedYield, unix.SYS_SCHED_YIELD},
		{"restart_syscall", arm64SysRestartSyscall, unix.SYS_RESTART_SYSCALL},
		{"tgkill", arm64SysTgkill, unix.SYS_TGKILL},
		{"sigaltstack", arm64SysSigaltstack, unix.SYS_SIGALTSTACK},
		{"rt_sigaction", arm64SysRtSigaction, unix.SYS_RT_SIGACTION},
		{"rt_sigprocmask", arm64SysRtSigprocmask, unix.SYS_RT_SIGPROCMASK},
		{"rt_sigreturn", arm64SysRtSigreturn, unix.SYS_RT_SIGRETURN},
		{"getpid", arm64SysGetpid, unix.SYS_GETPID},
		{"gettid", arm64SysGettid, unix.SYS_GETTID},
		{"brk", arm64SysBrk, unix.SYS_BRK},
		{"munmap", arm64SysMunmap, unix.SYS_MUNMAP},
		{"clone", arm64SysClone, unix.SYS_CLONE},
		{"mmap", arm64SysMmap, unix.SYS_MMAP},
		{"mprotect", arm64SysMprotect, unix.SYS_MPROTECT},
		{"madvise", arm64SysMadvise, unix.SYS_MADVISE},
		{"getrandom", arm64SysGetrandom, unix.SYS_GETRANDOM},
	}

	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s: constant %d != unix.SYS %d", tc.name, tc.got, tc.want)
		}
	}
}
