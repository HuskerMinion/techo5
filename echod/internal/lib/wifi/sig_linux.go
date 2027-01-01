//go:build linux

package wifi

import "syscall"

// sigRenew makes udhcpc ask for a lease again.
var sigRenew = syscall.SIGUSR1

// sigRelease makes udhcpc give its lease back: a DHCP release to the server it came from, and the
// address taken off the interface.
var sigRelease = syscall.SIGUSR2
