//go:build (dot && !cannoli) || panel

package bluetooth

import "testing"

// The Dot 2nd and 3rd gen make no connections, bonding is untried on the Echo 2nd gen, and the Panel app has
// no bluetoothd: none of them advertises pairing.
func TestPairingNotAdvertised(t *testing.T) {
	if pairable != 0 {
		t.Error("pairing is advertised where nothing can bond")
	}
}
