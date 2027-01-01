//go:build !(dot && lidar)

package zigbee

import "net"

// defaultFeature builds the Echo 4th gen's (laser) Zigbee and Thread radio backed by techo5-rcp.
func defaultFeature() *Feature {
	return build(programPath, func() (net.Listener, error) { return net.Listen("tcp", ":"+Port) })
}
