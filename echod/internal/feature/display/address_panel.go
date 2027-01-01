//go:build panel && !dot

package display

import (
	"net"
	"runtime"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
)

// On a panel the address shown is one the app reports: Android 11 and later refuse an app the netlink
// request net.Interfaces makes, and the settings sheet showed "-". The Wi-Fi's own first, then any
// other's, then the kernel's routed IPv4 source address (ordinary UDP socket, no netlink) when the app's
// interface file lags behind sleep/wake (Discussion #837).
func init() {
	address = panelAddress
}

// appWiFi and appAddresses are what the app reported (metrics). Variables, for tests.
var (
	appWiFi      = metrics.WiFiAddresses
	appAddresses = metrics.Addresses
)

func routedAddress() string {
	c, err := net.Dial("udp4", "192.0.2.1:80")
	if err != nil {
		return ""
	}
	defer c.Close()
	u, ok := c.LocalAddr().(*net.UDPAddr)
	if !ok || !u.IP.IsGlobalUnicast() || u.IP.IsLinkLocalUnicast() {
		return ""
	}
	if ip4 := u.IP.To4(); ip4 != nil {
		return ip4.String()
	}
	return ""
}

func panelAddress() string {
	for _, ips := range [][]net.IP{appWiFi(), appAddresses()} {
		for _, ip := range ips {
			if ip4 := ip.To4(); ip4 != nil {
				return ip4.String()
			}
		}
	}
	if runtime.GOOS == "android" {
		if s := routedAddress(); s != "" {
			return s
		}
		return "-"
	}
	return stackAddress()
}
