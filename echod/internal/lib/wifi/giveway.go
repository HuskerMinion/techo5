package wifi

import (
	"errors"
	"fmt"
	"time"
)

// Bringing a link back (Rejoin, RestartNet) gives way to everything else that works on the network: a
// setup, the hotspot, quiet hours, a network joined or forgotten. It does not begin while one of them is
// at it, which is checked and taken in one step, and one that comes along during it waits until there is
// a supplicant to talk to and nothing more will be stopped. Without that, quiet hours that began during a
// restart had told a supplicant to stay off that was then replaced by one that joined, for the night, and
// a restart could stop the hotspot's own supplicant.

// ErrHeld is Rejoin and RestartNet while something else works on the network, or the device is off it on
// purpose.
var ErrHeld = errors.New("wifi: the network is being set up, or off on purpose")

// errGaveWay is a restart cut short for something that came along; an ErrHeld too.
var errGaveWay = fmt.Errorf("wifi: the restart gave way: %w", ErrHeld)

// giveWayMost is the longest anything waits for a bring-back to end: the old supplicant going, the new
// one starting, and room. Usually it is a few seconds. A variable for the tests.
var giveWayMost = 45 * time.Second

// bringBack is one Rejoin or RestartNet under way.
type bringBack struct {
	who    string
	giveUp chan struct{} // closed when something else wants the network
	asked  bool          // giveUp is closed
	done   chan struct{} // closed when it has ended
}

// beginBringBack takes the network for who, unless anything has it, or the device is off it on purpose.
// It counts as a holder itself (Held) until end.
func beginBringBack(who string) (*bringBack, error) {
	setupHolds.Lock()
	defer setupHolds.Unlock()
	if len(setupHolds.by) > 0 || setupHolds.using > 0 || setupHolds.back != nil || Paused() {
		return nil, ErrHeld
	}
	b := &bringBack{who: who, giveUp: make(chan struct{}), done: make(chan struct{})}
	setupHolds.back = b
	setHoldLocked(who, true)
	return b, nil
}

func (b *bringBack) end() {
	setupHolds.Lock()
	defer setupHolds.Unlock()
	setupHolds.back = nil
	setHoldLocked(b.who, false)
	close(b.done)
}

// gaveWay is whether something asked for the network.
func (b *bringBack) gaveWay() bool {
	select {
	case <-b.giveUp:
		return true
	default:
		return false
	}
}

// waitForBringBack asks a bring-back under way to end, and waits for it. Whoever calls it has made
// itself known first (a hold, the quiet flag, using), so that no other one begins.
func waitForBringBack() {
	setupHolds.Lock()
	b := setupHolds.back
	if b != nil && !b.asked {
		b.asked = true
		close(b.giveUp)
	}
	setupHolds.Unlock()
	if b == nil {
		return
	}
	t := time.NewTimer(giveWayMost)
	defer t.Stop()
	select {
	case <-b.done:
	case <-t.C:
	}
}

// useNetwork keeps a bring-back off while the saved networks or the link are changed by something that
// holds no SetupFlag, and returns what ends that.
func useNetwork() func() {
	setupHolds.Lock()
	setupHolds.using++
	setupHolds.Unlock()
	waitForBringBack()
	return func() {
		setupHolds.Lock()
		setupHolds.using--
		setupHolds.Unlock()
	}
}
