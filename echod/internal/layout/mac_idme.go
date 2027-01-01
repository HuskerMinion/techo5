//go:build !panel

package layout

import "os"

// readMAC is the address idme recorded at the factory: /proc/idme on Amazon's kernels, idme's area on
// the eMMC on TECHO5's mainline ones (readIDME).
func readMAC() ([]byte, error) {
	mac, err := readIDME("mac_addr", os.ReadFile)
	if err != nil && (Sparrow() || Ivy() || Iris()) {
		// No idme on the Lenovo Smart Clocks or Smart Display: the Wi-Fi chip's own address, as it is,
		// which stays the same across restarts.
		if b, werr := os.ReadFile("/sys/class/net/wlan0/address"); werr == nil {
			return b, nil
		}
	}
	return mac, err
}
