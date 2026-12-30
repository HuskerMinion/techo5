//go:build dot && (donut || lidar)

package bluetooth

import (
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

// pairable is nothing: bonding is untried on the Echo Dot 3rd gen, and the Echo Input and the Echo Plus
// 2nd gen make no connections.
const pairable = 0

// openCentral is bluetoothd's GATT client on the Echo Dot 3rd gen (donut, and its 2019 refresh crumpet),
// and nil on the Echo Input and the Echo Plus 2nd gen, whose proxy makes no connections: lending them
// there is untested. As on the Echo Dot 2nd gen (central_dot.go), the proxy scans through its own raw
// HCI socket and Connect makes the devices with Adapter1.ConnectDevice, which needs bluetoothd started
// with -E: techo5-dot's rootfs-donut boot.sh asks for that.
var openCentral = centralFor(lendsConnections())

// lendsConnections is whether this board lends Home Assistant connections. The Echo Input shares the Dot
// 3's board and build, and the Echo Plus 2nd gen this build, so it is asked at run time.
func lendsConnections() bool { return layout.Donut() && !layout.Cupcake() && !layout.Lidar() }

// centralFor is openCentral for a board that lends connections (on), or nil.
func centralFor(on bool) func(func(string, uint16, []byte), func(string)) (central, error) {
	if !on {
		return nil
	}
	return func(value func(string, uint16, []byte), lost func(string)) (central, error) {
		return bluez.OpenCentral(value, lost)
	}
}
