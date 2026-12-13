//go:build !panel

package layout

import "os"

// readMAC is the address idme recorded at the factory: /proc/idme on Amazon's kernels, idme's area on
// the eMMC on TECHO5's mainline ones (readIDME).
func readMAC() ([]byte, error) {
	mac, err := readIDME("mac_addr", os.ReadFile)
	if err != nil && Sparrow() {
		// No idme on the Lenovo Smart Clock: the Wi-Fi chip's own address, as it is.
		if b, werr := os.ReadFile("/sys/class/net/wlan0/address"); werr == nil {
			return b, nil
		}
	}
	return mac, err
}
