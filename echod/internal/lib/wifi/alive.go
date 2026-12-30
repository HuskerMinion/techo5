package wifi

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// netClass is the kernel's folder of network interfaces; a variable, for tests.
var netClass = "/sys/class/net"

// Unreadable is Status.State when the supplicant did not say: gone, or not answering.
const Unreadable = "no supplicant"

// Carrier is whether the kernel has the Wi-Fi interface associated, which needs no supplicant to say so.
// An interface that is down has no carrier to read, which is no.
func Carrier() bool {
	b, err := os.ReadFile(filepath.Join(netClass, iface(), "carrier"))
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// Received is how many packets the Wi-Fi interface has taken in, 0 when that cannot be read.
func Received() uint64 {
	b, err := os.ReadFile(filepath.Join(netClass, iface(), "statistics", "rx_packets"))
	if err != nil {
		return 0
	}
	n, _ := strconv.ParseUint(strings.TrimSpace(string(b)), 10, 64)
	return n
}
