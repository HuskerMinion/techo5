//go:build !dot && linux && !panel

package improv

// Open offers Wi-Fi setup over Bluetooth because it was asked for on the screen: whoever tapped is at
// the device, so a network is taken at once. One already up stays up.
func Open() {
	m := Get()
	// One being closed (its join still running) is not up: the ask waits for it to end.
	if m.isOpen() && m.Status().Phase != Off {
		return
	}
	m.show(Status{Phase: Starting})
	select {
	case m.asks <- tapped:
	default:
	}
}

// Close ends the offer, and drops one asked for that has not started.
func Close() {
	m := Get()
	select {
	case <-m.asks:
	default:
	}
	if m.isOpen() {
		select {
		case m.stop <- struct{}{}:
		default:
		}
	}
	m.show(Status{})
}

// Now is the offer as it stands.
func Now() Status { return Get().Status() }
