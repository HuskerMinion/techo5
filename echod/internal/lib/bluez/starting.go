package bluez

import (
	"errors"
	"os"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// ErrStarting is what everything that opens the adapter gets while the boot script is still bringing
// Bluetooth up. The callers try again, as they do for a bluetoothd that is not there yet.
var ErrStarting = errors.New("bluez: Bluetooth is still starting")

// startingFor caps the wait for the boot script's marker: one left by a start that was killed must not
// keep Bluetooth off for good. It is counted from when the daemon first saw the marker and not from the
// file's own time, which the clock being set during the boot would put years back.
const startingFor = 150 * time.Second

var (
	// startingHere is where the boot script starts Bluetooth beside the daemon (BT_EARLY, device.conf):
	// the ThinkSmart View. Everywhere else hci0 is set up before the daemon runs, and the same marker
	// there is a restarted bridge's (techo5-lib.sh t5_bt_again), which holds up Secure Connections alone.
	startingHere   = layout.ThinkSmart
	startingMarker = "/run/techo5-bt-again.busy"

	startingMu    sync.Mutex
	startingSince time.Time
)

// Starting is whether the boot script still has the controller to itself, for what reaches it without this
// package (the wall clock's RFCOMM link and raw HCI socket): it waits and asks again. Always false where
// Bluetooth is up before the daemon, and never true for longer than startingFor.
func Starting() bool { return starting(time.Now()) != nil }

// starting is ErrStarting while the boot script has the controller to itself, else nil: it powers the
// controller off and on once (t5_bt_stack), which would end a scan or a pairing begun before that.
func starting(now time.Time) error {
	if !startingHere() {
		return nil
	}
	startingMu.Lock()
	defer startingMu.Unlock()
	if _, err := os.Stat(startingMarker); err != nil {
		startingSince = time.Time{}
		return nil
	}
	if startingSince.IsZero() {
		startingSince = now
	}
	if now.Sub(startingSince) >= startingFor {
		return nil
	}
	return ErrStarting
}
