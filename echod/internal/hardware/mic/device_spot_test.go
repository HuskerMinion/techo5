//go:build spot

package mic

import "testing"

// On 4.9 the Spot's capture is device 22; on 6.18, only where no mt8163rook card is found at all, it
// is the card's second PCM. A mt8163rook card without the stream is an error (captureDevice).
func TestSpotFallbackDeviceByKernel(t *testing.T) {
	if got := fallbackDevice(false); got != 22 {
		t.Errorf("4.9 Spot capture device = %d, want 22", got)
	}
	if got := fallbackDevice(true); got != 1 {
		t.Errorf("6.18 Spot capture device = %d, want 1", got)
	}
}
