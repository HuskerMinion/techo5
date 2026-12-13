//go:build linux && arm

package vendorwake

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestARMSyscallNumbersMatchUnix verifies on GOARCH=arm that every hard-coded
// standard ARM EABI syscall number in seccomp_linux.go matches golang.org/x/sys/unix.
func TestARMSyscallNumbersMatchUnix(t *testing.T) {
	checks := []struct {
		name string
		got  uint32
		want uint32
	}{
		{"exit", armSysExit, unix.SYS_EXIT},
		{"read", armSysRead, unix.SYS_READ},
		{"write", armSysWrite, unix.SYS_WRITE},
		{"open", armSysOpen, unix.SYS_OPEN},
		{"close", armSysClose, unix.SYS_CLOSE},
		{"execve", armSysExecve, unix.SYS_EXECVE},
		{"lseek", armSysLseek, unix.SYS_LSEEK},
		{"getpid", armSysGetpid, unix.SYS_GETPID},
		{"getuid", armSysGetuid, unix.SYS_GETUID},
		{"brk", armSysBrk, unix.SYS_BRK},
		{"getgid", armSysGetgid, unix.SYS_GETGID},
		{"geteuid", armSysGeteuid, unix.SYS_GETEUID},
		{"getegid", armSysGetegid, unix.SYS_GETEGID},
		{"fcntl", armSysFcntl, unix.SYS_FCNTL},
		{"getppid", armSysGetppid, unix.SYS_GETPPID},
		{"gettimeofday", armSysGettimeofday, unix.SYS_GETTIMEOFDAY},
		{"munmap", armSysMunmap, unix.SYS_MUNMAP},
		{"fstat", armSysFstat, unix.SYS_FSTAT},
		{"sigreturn", armSysSigreturn, unix.SYS_SIGRETURN},
		{"clone", armSysClone, unix.SYS_CLONE},
		{"mprotect", armSysMprotect, unix.SYS_MPROTECT},
		{"_llseek", armSysLlseek, unix.SYS__LLSEEK},
		{"readv", armSysReadv, unix.SYS_READV},
		{"writev", armSysWritev, unix.SYS_WRITEV},
		{"sched_yield", armSysSchedYield, unix.SYS_SCHED_YIELD},
		{"nanosleep", armSysNanosleep, unix.SYS_NANOSLEEP},
		{"mremap", armSysMremap, unix.SYS_MREMAP},
		{"prctl", armSysPrctl, unix.SYS_PRCTL},
		{"rt_sigreturn", armSysRtSigreturn, unix.SYS_RT_SIGRETURN},
		{"rt_sigaction", armSysRtSigaction, unix.SYS_RT_SIGACTION},
		{"rt_sigprocmask", armSysRtSigprocmask, unix.SYS_RT_SIGPROCMASK},
		{"pread64", armSysPread64, unix.SYS_PREAD64},
		{"sigaltstack", armSysSigaltstack, unix.SYS_SIGALTSTACK},
		{"mmap2", armSysMmap2, unix.SYS_MMAP2},
		{"stat64", armSysStat64, unix.SYS_STAT64},
		{"lstat64", armSysLstat64, unix.SYS_LSTAT64},
		{"fstat64", armSysFstat64, unix.SYS_FSTAT64},
		{"getuid32", armSysGetuid32, unix.SYS_GETUID32},
		{"getgid32", armSysGetgid32, unix.SYS_GETGID32},
		{"geteuid32", armSysGeteuid32, unix.SYS_GETEUID32},
		{"getegid32", armSysGetegid32, unix.SYS_GETEGID32},
		{"getdents64", armSysGetdents64, unix.SYS_GETDENTS64},
		{"madvise", armSysMadvise, unix.SYS_MADVISE},
		{"fcntl64", armSysFcntl64, unix.SYS_FCNTL64},
		{"gettid", armSysGettid, unix.SYS_GETTID},
		{"futex", armSysFutex, unix.SYS_FUTEX},
		{"sched_getaffinity", armSysSchedGetaffinity, unix.SYS_SCHED_GETAFFINITY},
		{"exit_group", armSysExitGroup, unix.SYS_EXIT_GROUP},
		{"set_tid_address", armSysSetTidAddress, unix.SYS_SET_TID_ADDRESS},
		{"clock_gettime", armSysClockGettime, unix.SYS_CLOCK_GETTIME},
		{"clock_getres", armSysClockGetres, unix.SYS_CLOCK_GETRES},
		{"clock_nanosleep", armSysClockNanosleep, unix.SYS_CLOCK_NANOSLEEP},
		{"tgkill", armSysTgkill, unix.SYS_TGKILL},
		{"openat", armSysOpenat, unix.SYS_OPENAT},
		{"fstatat64", armSysFstatat64, unix.SYS_FSTATAT64},
		{"readlinkat", armSysReadlinkat, unix.SYS_READLINKAT},
		{"faccessat", armSysFaccessat, unix.SYS_FACCESSAT},
		{"set_robust_list", armSysSetRobustList, unix.SYS_SET_ROBUST_LIST},
		{"getrandom", armSysGetrandom, unix.SYS_GETRANDOM},
		{"membarrier", armSysMembarrier, unix.SYS_MEMBARRIER},
		{"statx", armSysStatx, unix.SYS_STATX},
		{"rseq", armSysRseq, unix.SYS_RSEQ},
	}

	for _, tc := range checks {
		if tc.got != tc.want {
			t.Errorf("%s: constant %d != unix.SYS %d", tc.name, tc.got, tc.want)
		}
	}
}
