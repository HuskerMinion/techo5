//go:build panel

package netguard

import (
	"net"
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// On a panel the device's own addresses are the ones the app reports: Android 11 and later refuse an app
// the netlink request net.InterfaceAddrs makes (metrics/addresses_panel.go). Every interface it
// reports counts, USB tethering's too, which is left out only of what mDNS advertises. Before the app
// has said, fail safe without asking netlink on Android.
func init() {
	stack := OwnIP
	OwnIP = func(ip net.IP) bool {
		own := metrics.OwnAddresses()
		if len(own) == 0 {
			if runtime.GOOS == "android" {
				return true
			}
			return stack(ip)
		}
		for _, a := range own {
			if a.Equal(ip) {
				return true
			}
		}
		if runtime.GOOS == "android" && ip != nil {
			if c, err := net.DialUDP("udp", nil, &net.UDPAddr{IP: ip, Port: 80}); err == nil {
				local, _ := c.LocalAddr().(*net.UDPAddr)
				_ = c.Close()
				if local != nil && local.IP.Equal(ip) {
					return true
				}
			}
		}
		return false
	}
}
