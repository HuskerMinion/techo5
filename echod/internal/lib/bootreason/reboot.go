package bootreason

import (
	"sync"
	"sync/atomic"
	"time"
)

// What has to be done before the daemon reboots the device itself. A reboot by the system call ends the
// process where it stands, without the stop that runs everything's last words (feature/detect moves the
// wake clips waiting in RAM to the storage as it stops), so what has to outlive it registers here and
// is run first, in every reboot the daemon makes (Reboot).

var (
	hooksMu sync.Mutex
	hooks   []func()
	waits   []func()

	resetting atomic.Bool
)

// BeforeReboot has fn run before every reboot the daemon makes, in the order registered. fn must be
// quick: the device is going down.
func BeforeReboot(fn func()) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	hooks = append(hooks, fn)
}

// BeforeRebootWait has fn run before every reboot the daemon makes, before the quick ones, and waited for up to
// waitTime: for what must not be lost and can take its time. fn must return at once where there is nothing.
func BeforeRebootWait(fn func()) {
	hooksMu.Lock()
	defer hooksMu.Unlock()
	waits = append(waits, fn)
}

// runHooks runs what BeforeRebootWait and BeforeReboot registered.
func runHooks() {
	hooksMu.Lock()
	long, quick := append([]func(){}, waits...), append([]func(){}, hooks...)
	hooksMu.Unlock()
	runList(long, waitTime)
	runList(quick, hookTime)
}

func runList(list []func(), most time.Duration) {
	if len(list) == 0 {
		return
	}
	// Each hook is kept from stopping the reboot: a panic in one is caught, and all of them get at
	// their time (hookTime, waitTime). The reboot comes after a slot was put on trial (update), so a hook that never
	// returned would leave the device on the old slot until someone pulled the plug.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, fn := range list {
			func() {
				defer func() { _ = recover() }()
				fn()
			}()
		}
	}()
	select {
	case <-done:
	case <-time.After(most):
	}
}

// hookTime is how long the hooks before a reboot may take, together; a variable, for tests.
var hookTime = 5 * time.Second

// waitTime is the same for BeforeRebootWait's.
var waitTime = 3 * time.Minute

// Resetting says the restart coming is a reset for someone else (feature/firstrun), which deletes what
// the device keeps: nothing is to be saved for it, as it would only be written and then deleted.
func Resetting() { resetting.Store(true) }

// IsReset is whether the restart coming is a reset (Resetting).
func IsReset() bool { return resetting.Load() }
