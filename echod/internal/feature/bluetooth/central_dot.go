//go:build dot && !cannoli

package bluetooth

import (
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

// pairable is nothing: bonding is untried on the Echo 2nd gen, and the Dot 2nd and 3rd gen make no
// connections.
const pairable = 0

// openCentral is bluetoothd's GATT client on the Echo 2nd gen, and nil on the Dot 2nd and 3rd gen and the
// Echo Plus 2nd gen, whose proxy makes no connections: lending them there is untested.
var openCentral = centralFor(layout.Radar())

// centralFor is openCentral for a board. The Echo 2nd gen (radar) shares its build with the Dot 2nd gen,
// so this is asked at run time rather than by a build tag. As on the Echo Dot 5th gen
// (central_cannoli.go), the proxy scans through its own raw HCI socket and Connect makes the devices
// with Adapter1.ConnectDevice, which needs bluetoothd started with -E: techo5-dot's boot.sh asks for
// that on this board alone.
func centralFor(radar bool) func(func(string, uint16, []byte), func(string)) (central, error) {
	if !radar {
		return nil
	}
	return func(value func(string, uint16, []byte), lost func(string)) (central, error) {
		return bluez.OpenCentral(value, lost)
	}
}
