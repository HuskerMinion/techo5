//go:build linux

package ble

import (
	"testing"
	"time"
)

// The kernel powering hci0 on resets the controller, and the scan and the beacon are gone with that.
func TestTheScanComesBackAfterAReset(t *testing.T) {
	for _, scanning := range []bool{true, false} {
		quickRetake(t)
		r, peer := pausedRadio(t, scanning)
		r.beacon = testBeacon

		feed(t, r, packet(cmdReset, nil))
		wantWritten(t, "a reset, at once", peer, nil)
		time.Sleep(80 * time.Millisecond)
		wantWritten(t, "after a reset", peer, restarted(scanning))
	}
}

// Until its power-on is through hci0 takes no command: the scan is asked for again, and not forever.
func TestTheScanIsAskedForAgainWhileTheControllerIsDown(t *testing.T) {
	quickRetake(t)
	r, peer := pausedRadio(t, true)
	up := r.fd
	r.mu.Lock()
	r.fd = -1
	r.mu.Unlock()

	feed(t, r, packet(cmdReset, nil))
	time.Sleep(70 * time.Millisecond)
	r.mu.Lock()
	r.fd = up
	r.mu.Unlock()
	time.Sleep(80 * time.Millisecond)
	if got := written(peer); len(got) != 3 {
		t.Fatalf("once the controller was up: wrote %x, want the scan once", got)
	}

	r.mu.Lock()
	r.fd = -1
	r.mu.Unlock()
	feed(t, r, packet(cmdReset, nil))
	time.Sleep(retakeAfter * (retakeTries + 10))
	r.mu.Lock()
	failed := r.retakeFailed
	r.fd = up
	r.mu.Unlock()
	if failed != retakeTries {
		t.Fatalf("a controller that stays down was tried %d times, want %d", failed, retakeTries)
	}

	feed(t, r, packet(cmdReset, nil))
	r.mu.Lock()
	defer r.mu.Unlock()
	r.open = false // the timer this started has nothing left to do
	if r.retakeFailed != 0 {
		t.Fatal("the next reset does not start the count again")
	}
}
