// Package hwdog feeds the board's hardware watchdog from the daemon, so a device whose daemon has
// frozen restarts by itself instead of staying stuck.
//
// Left alone, the kernel feeds the watchdog itself (its watchdogd thread), and that only stops if the
// kernel stops: a Show 5 2nd gen whose daemon, screen and network all froze stayed that way for four
// hours, its kernel feeding the watchdog the whole time, until it was unplugged, and unplugging
// cleared the kernel's log of what had happened (pstore lives in RAM). Fed from here instead, a
// frozen daemon stops the feeding, the board restarts warm, and boot.sh keeps what pstore held.
package hwdog

import (
	"errors"
	"os"
	"time"
)

// Path is the watchdog's device node.
var Path = "/dev/watchdog"

// want is the timeout asked of the watchdog, where its driver takes one: long enough for the kernel to
// report the tasks that are stuck (hungTaskSecs) before the board restarts.
const want = 60

// hungTaskSecs is what the kernel's hung-task check is set to where the daemon feeds the watchdog:
// the vendor kernels' 120 s would never be reached before the restart, and the MT8163 watchdog will
// not take a timeout longer than its 31 s, so a task stuck for 10 s is reported (in 10 to 20 s)
// before the board restarts.
const hungTaskSecs = 10

// feedEvery is how often the watchdog is fed for a timeout of t seconds: a second short of half of
// it, which leaves more than half the timeout for a busy moment, and never more often than every
// second. Not more often than that: the MT8163 kernel logs every feed from user space ("[WDK]: kick
// Ex WDT"), and each line pushes older ones out of dmesg and the pstore console (RAM, not flash).
func feedEvery(t int) time.Duration {
	d := time.Duration(t)*time.Second/2 - time.Second
	return max(d, time.Second)
}

// ErrNone is returned where the board has no watchdog the daemon can feed.
var ErrNone = errors.New("hwdog: no watchdog")

func exists() bool {
	_, err := os.Stat(Path)
	return err == nil
}
