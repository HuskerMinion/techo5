package bootreason

import "syscall"

// reboot is the system call; a variable, for tests.
var reboot = func() error { return syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART) }

// flush writes what the filesystems still hold in RAM to the storage; a variable, for tests, where it
// would sync every disk of the machine the tests run on and take as long as that machine's other work
// makes it.
var flush = syscall.Sync

// Reboot restarts the device now, for why: what has to outlive the process runs first (BeforeReboot),
// the reason is left for the next boot (Mark), and the filesystems are synced. A reboot that fails takes
// its mark back and says why; the process goes on.
func Reboot(why string) error {
	runHooks()
	Mark(why)
	flush()
	if err := reboot(); err != nil {
		Unmark()
		return err
	}
	return nil
}
