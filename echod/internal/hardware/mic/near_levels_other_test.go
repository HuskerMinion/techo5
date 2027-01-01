//go:build !dot || donut || cannoli || lidar || iris || octave

package mic

import "testing"

// Every board but the Echo Dot 2 and the Echo 2nd gen keeps the levels it had before #948, at every
// analog gain: -58 dBFS least voice, -64 dBFS lowest floor, +30 dB over the reference unconverged.
func TestBoardNearLevelsAreTheGenericOnesHere(t *testing.T) {
	want := nearLevels{minMS: 1.6e-6 * 32768 * 32768, minFloorMS: 4e-7 * 32768 * 32768, overRef: 1000}
	for _, gain := range []int{0, 20, 26, 40, 59} {
		if got := boardNear(gain); got != want {
			t.Errorf("gain %d dB: got %+v, want %+v", gain, got, want)
		}
		c := newCanceller()
		c.atGain(gain)
		if got := c.levels(); got != want {
			t.Errorf("gain %d dB, on a canceller: got %+v, want %+v", gain, got, want)
		}
	}
}
