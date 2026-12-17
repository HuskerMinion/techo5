//go:build linux && arm

package sandbox

import (
	"testing"

	"golang.org/x/sys/unix"
)

// TestExtractARMSyscallNumbersMatchUnix verifies the extra ARM EABI constant
// added for the parser seccomp table against golang.org/x/sys/unix on GOARCH=arm.
func TestExtractARMSyscallNumbersMatchUnix(t *testing.T) {
	if armSysRestartSyscall != unix.SYS_RESTART_SYSCALL {
		t.Errorf("restart_syscall: constant %d != unix.SYS %d", armSysRestartSyscall, unix.SYS_RESTART_SYSCALL)
	}
}
