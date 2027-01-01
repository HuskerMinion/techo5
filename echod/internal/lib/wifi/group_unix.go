//go:build unix

package wifi

import (
	"os/exec"
	"syscall"
)

// ownGroup puts cmd in a process group of its own, all of which ends with its context: a shell's sleep or
// wpa_cli goes with it, while a supplicant or DHCP client that has gone to the background, in a session
// of its own, stays.
func ownGroup(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
}
