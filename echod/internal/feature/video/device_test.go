//go:build !dot

package video

import "testing"

// Only a loopback address is the device's own controller: not its Wi-Fi address, a private one, a
// name, a zoned link-local, an address with its port still on, or nothing at all.
func TestOnlyLoopbackIsTheDevice(t *testing.T) {
	for _, from := range []string{"127.0.0.1", "127.8.9.10", "::1", "::ffff:127.0.0.1"} {
		if !FromDevice(from) {
			t.Errorf("%q is not taken for the device", from)
		}
	}
	for _, from := range []string{"", "192.168.1.30", "10.0.0.1", "0.0.0.0", "::", "fe80::1%lo", "localhost",
		"127.0.0.1.example.com", "127.0.0.1:8181", "[::1]"} {
		if FromDevice(from) {
			t.Errorf("%q is taken for the device", from)
		}
	}
}
