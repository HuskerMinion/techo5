//go:build !dot && !panel

package bluetooth

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Where the proxy scans through BlueZ (hardware/ble/bluez.go: the Shows and the Spot), discovery scans
// without a break and reports every advertisement it hears, on a chip whose Wi-Fi and Bluetooth share
// the radio. With the proxy on, what the Spot played broke up (techo5-spot#10), and a Show, scanning the
// same way on the same kind of chip, has nothing to keep it from doing so too; the Dots, scanning
// their own way a tenth of the time, play on. So while the speaker plays (a reply, a sound, music, a
// phone playing to the device over Bluetooth), the proxy scans a quarter of the time, a second in every
// four. A connection being made pauses the scanner too; the pauses nest, so neither undoes the other.
const (
	playScan = time.Second
	playRest = 3 * time.Second
)

// restWhilePlaying runs for as long as the daemon does.
func (b *Proxy) restWhilePlaying() {
	if b.links.pause == nil {
		return
	}
	rest(nil, b.links.pause, playScan, playRest, func() bool { return b.Enabled() && playing() })
}

// rest pauses the scanner for restFor after every scanFor that wanted says it should, until stop closes,
// which only a test does.
func rest(stop <-chan struct{}, pause func() (resume func()), scanFor, restFor time.Duration, wanted func() bool) {
	for {
		select {
		case <-stop:
			return
		case <-time.After(scanFor):
		}
		if !wanted() {
			continue
		}
		resume := pause()
		select {
		case <-stop:
		case <-time.After(restFor):
		}
		resume()
	}
}

// playing is whether the speaker plays anything: a reply, a sound, music.
func playing() bool {
	s := speaker.Sound()
	return s.Busy() || s.Backgrounds().Playing() != nil
}
