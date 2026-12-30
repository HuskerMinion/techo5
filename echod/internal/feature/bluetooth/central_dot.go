//go:build dot && !donut && !cannoli && !lidar

package bluetooth

import (
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

// pairable is nothing: bonding is untried on the Echo Dot 2nd gen and the Echo 2nd gen.
const pairable = 0

// openCentral is bluetoothd's GATT client on the Echo Dot 2nd gen and the Echo 2nd gen, which share this
// build. As on the Echo Dot 5th gen (central_cannoli.go), the proxy scans through its own raw HCI socket and
// Connect makes the devices with Adapter1.ConnectDevice, which needs bluetoothd started with -E:
// techo5-dot's boot.sh asks for that on both boards.
var openCentral = func(value func(string, uint16, []byte), lost func(string)) (central, error) {
	return bluez.OpenCentral(value, lost)
}
