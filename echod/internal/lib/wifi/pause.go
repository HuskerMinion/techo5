package wifi

import (
	"context"
	"os"
)

// QuietFlag, while present, tells the boot scripts' network keeper that the device is off the network
// on purpose (Pause), so it neither starts the supplicant again nor reboots the device for being
// offline. It lives in /run, so a reboot clears it.
const QuietFlag = "/run/techo5/wifi-quiet"

// quietFlag is QuietFlag, a variable so that a test can put it somewhere harmless.
var quietFlag = QuietFlag

// Paused is whether the device is off the network on purpose now (Pause).
func Paused() bool {
	_, err := os.Stat(quietFlag)
	return err == nil
}

// Pause leaves the network and keeps off it: the supplicant drops the connection and, unlike when the
// network merely goes away, does not look for it or any other it knows, so the radio sends nothing
// until Resume. The saved networks stay as they are.
func Pause(ctx context.Context) error {
	// Marked first: the keeper must not take the disconnect for a fault in between.
	_ = os.WriteFile(quietFlag, []byte("1"), 0o644)
	// And told to the supplicant that stays: one a restart is about to stop would take it with it.
	waitForBringBack()
	if _, err := cli(ctx, "disconnect"); err != nil {
		_ = os.Remove(quietFlag)
		return err
	}
	return nil
}

// Resume lets the supplicant look for its networks again and join the first it finds, as it does
// after a start. It changes nothing on a device that was not paused.
//
// The mark goes even when the supplicant could not be told, as when it died during the pause: what starts a
// new one (the network keeper, RestartNet) keeps off while the mark is there, and the device stayed off the
// network until it was unplugged. The error says to ask again, for a supplicant that was only slow.
func Resume(ctx context.Context) error {
	_, err := cli(ctx, "reconnect")
	_ = os.Remove(quietFlag)
	return err
}
