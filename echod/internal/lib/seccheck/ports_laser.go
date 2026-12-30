//go:build (dot && cannoli && brownie && laser) || (dot && lidar)

package seccheck

// boardTCPPort is a port only this board serves: the Zigbee and Thread radio of the Echo 4th gen
// and the Echo Plus 2nd gen (feature/zigbee), which nothing listens on unless its switch is on.
func boardTCPPort(port int) bool { return port == 6638 }
