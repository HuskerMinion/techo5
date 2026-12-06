package wifiwatch

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
)

// Only a sender on the network keeps the watchers off: a phone over Bluetooth or a video's sound plays
// as a received track too, and says nothing about the Wi-Fi.
func TestOnlyNetworkSendersHoldTheWatchersOff(t *testing.T) {
	for name, want := range map[string]bool{
		"AirPlay":                         true,
		"Spotify":                         true,
		"DLNA":                            true,
		media.BluetoothPrefix + "A Phone": false,
		"Video":                           false,
		"":                                false,
	} {
		if got := overNetwork(name); got != want {
			t.Errorf("overNetwork(%q) = %v, want %v", name, got, want)
		}
	}
}
