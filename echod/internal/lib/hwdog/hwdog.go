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

// want is the timeout asked of the watchdog: long enough for the kernel to report the tasks that are
// stuck (hungTaskSecs) before the board restarts, so the kept log says what froze.
const want = 60

// hungTaskSecs is what the kernel's hung-task check is set to where the daemon feeds the watchdog:
// the vendor kernels' 120 s would never be reached before the restart.
const hungTaskSecs = 20

// feedEvery is how often the watchdog is fed for a timeout of t seconds: a quarter of it, so a busy
// moment never comes near it, and never less often than every second.
func feedEvery(t int) time.Duration {
	d := time.Duration(t) * time.Second / 4
	return max(d, time.Second)
}

// ErrNone is returned where the board has no watchdog the daemon can feed.
var ErrNone = errors.New("hwdog: no watchdog")

func exists() bool {
	_, err := os.Stat(Path)
	return err == nil
}
