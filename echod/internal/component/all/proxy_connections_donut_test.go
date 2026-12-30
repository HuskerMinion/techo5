//go:build dot && (donut || lidar)

package all

import "github.com/HuskerMinion/techo5/echod/internal/layout"

// bluetooth_proxy_connections is put up on the Echo Dot 3rd gen, whose proxy lends connections through
// bluetoothd (feature/bluetooth/central_donut.go); the Echo Input's and the Echo Plus 2nd gen's makes none.
func noProxyConnections() []string {
	if layout.Donut() && !layout.Cupcake() && !layout.Lidar() {
		return nil
	}
	return []string{"bluetooth_proxy_connections"}
}
