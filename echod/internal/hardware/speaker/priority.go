package speaker

import (
	"log/slog"
	"runtime"

	"golang.org/x/sys/unix"
)

// writeNice is the nice level of the thread that writes the speaker's periods. A full CPU (an add-on
// such as the Browser decoding YouTube in software on a Show 5 2nd gen's four A53 cores, 84-100%
// busy) otherwise leaves it waiting behind everything else at the default level, and the card runs
// dry: 100 underruns in 90 seconds, heard as crackle (desk unit, 2026-12-14). The loop sleeps in the
// card's write almost all the time and renders a period in well under its length, so a stronger
// weight costs the rest nothing while it keeps up. A nice level rather than a real-time policy: a
// fault that kept the loop busy would then only slow the device, not stop it.
const writeNice = -10

// raiseWritePriority locks the calling goroutine to its thread and lowers that thread's nice level
// (Linux keeps one per thread; PRIO_PROCESS with who 0 is the calling thread). The returned function
// puts both back, for a deferred call when the loop ends.
func raiseWritePriority() func() {
	runtime.LockOSThread()
	old, err := unix.Getpriority(unix.PRIO_PROCESS, 0)
	if err != nil {
		runtime.UnlockOSThread()
		slog.Warn("speaker: reading the write thread's priority failed", "err", err)
		return func() {}
	}
	// getpriority's raw syscall answers 20 - nice (1..40); x/sys returns it as is.
	oldNice := 20 - old
	if err := unix.Setpriority(unix.PRIO_PROCESS, 0, writeNice); err != nil {
		runtime.UnlockOSThread()
		slog.Warn("speaker: raising the write thread's priority failed", "err", err)
		return func() {}
	}
	return func() {
		if err := unix.Setpriority(unix.PRIO_PROCESS, 0, oldNice); err != nil {
			// Never hand a raised thread back to the scheduler's pool: keep it locked, and Go retires it
			// with the goroutine.
			return
		}
		runtime.UnlockOSThread()
	}
}
