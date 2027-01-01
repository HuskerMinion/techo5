//go:build linux

package hwdog

import (
	"log/slog"
	"os"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/unix"

	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// Start opens the watchdog and feeds it from a goroutine of its own until the returned stop is
// called. stop tells the watchdog the daemon is going on purpose (the magic close, a 'V' written
// before closing), so a daemon stopped for an update or a restart leaves the board running; the
// kernel's own thread takes the feeding back. A daemon that dies without stop (a crash, SIGKILL)
// leaves the watchdog running: init starts it again and it opens the watchdog well inside the timeout.
//
// Only one goroutine is needed: it stops when the whole process stops, which is the freeze this is
// for. A daemon that is alive with one part stuck keeps the board up, as before.
func Start() (stop func(), timeout int, err error) {
	if !exists() {
		return func() {}, 0, ErrNone
	}
	f, err := os.OpenFile(Path, os.O_WRONLY, 0)
	if err != nil {
		return func() {}, 0, err
	}
	fd := int(f.Fd())
	_ = unix.IoctlSetPointerInt(fd, unix.WDIOC_SETTIMEOUT, want) // a driver that cannot keeps its own
	timeout, terr := unix.IoctlGetInt(fd, unix.WDIOC_GETTIMEOUT)
	if terr != nil || timeout <= 0 {
		timeout = 30 // unknown: feed as for the shortest seen on these boards (31 s)
	}
	_ = os.WriteFile("/proc/sys/kernel/hung_task_timeout_secs", []byte(strconv.Itoa(hungTaskSecs)+"\n"), 0o644)

	done := make(chan struct{})
	var mu sync.Mutex
	feed := func() {
		mu.Lock()
		defer mu.Unlock()
		if f != nil {
			_, _ = f.Write([]byte{0})
		}
	}
	feed()
	safe.Go("hardware watchdog", func() {
		t := time.NewTicker(feedEvery(timeout))
		defer t.Stop()
		for {
			select {
			case <-done:
				return
			case <-t.C:
				feed()
			}
		}
	})
	var once sync.Once
	stop = func() {
		once.Do(func() {
			close(done)
			mu.Lock()
			defer mu.Unlock()
			if _, err := f.Write([]byte("V")); err != nil {
				slog.Warn("hardware watchdog: magic close not written", "err", err)
			}
			_ = f.Close()
			f = nil
		})
	}
	return stop, timeout, nil
}
