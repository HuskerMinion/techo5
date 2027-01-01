//go:build dot && (donut || lidar)

package bluetooth

import "testing"

// The Echo Dot 3rd gen, the Echo Input and the Echo Plus 2nd gen make no connections, so add-ons are
// offered none there (addonhost.startBLE).
func TestNoConnectionsWithoutAGATTClient(t *testing.T) {
	if CanConnect() {
		t.Fatal("CanConnect is true on a build with no GATT client")
	}
}
