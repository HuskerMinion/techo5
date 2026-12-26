//go:build dot && cannoli && brownie && laser

package seccheck

// boardTCPPort is a port only this board serves: the Echo 4th gen's Zigbee and Thread radio
// (feature/zigbee), which nothing listens on unless its switch is on.
func boardTCPPort(port int) bool { return port == 6638 }
