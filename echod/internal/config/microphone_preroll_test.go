package config

import (
	"testing"
	"time"
)

// The pre-roll length is left to the device until it is set, and never outside its range, however it came
// to be in the file.
func TestPrerollLengthStaysInItsRange(t *testing.T) {
	for set, want := range map[int]time.Duration{
		0:    0,
		-200: 0,
		600:  600 * time.Millisecond,
		5000: MaxPrerollLength * time.Millisecond,
	} {
		if got := (Microphone{PrerollLength: set}).Preroll(); got != want {
			t.Errorf("pre-roll length %d: %v, want %v", set, got, want)
		}
	}
}
