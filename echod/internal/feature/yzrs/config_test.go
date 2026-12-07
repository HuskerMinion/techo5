//go:build !dot && !spot

package yzrs

import "testing"

// The PTT listener and the PC must both be private IPv4 addresses (yzrs.json).
func TestPrivateIPv4(t *testing.T) {
	for s, want := range map[string]bool{
		"192.168.1.20": true, "10.0.0.5": true, "172.16.3.4": true,
		"8.8.8.8": false, "127.0.0.1": false, "fd00::1": false, "": false, "192.168.1": false,
	} {
		if got := privateIPv4(s); got != want {
			t.Errorf("privateIPv4(%q) = %v, want %v", s, got, want)
		}
	}
}
