//go:build spot

package screen

import "testing"

// pinSpotKernel sets unblankOnOpen to the 4.9 Spot's or the 6.18 Spot's for one test. A test host on
// a non-4.x kernel reads as 6.18, so a test that depends on it says which it means.
func pinSpotKernel(t *testing.T, mainline bool) {
	t.Helper()
	restore := unblankOnOpen
	t.Cleanup(func() { unblankOnOpen = restore })
	unblankOnOpen = spotUnblank(mainline)
}

// fb0 is unblanked on open on 6.18, where it is DRM's fbdev emulation, and not on 4.9.
func TestTheSpotUnblanksOnlyOn618(t *testing.T) {
	pinSpotKernel(t, false)
	if unblankOnOpen {
		t.Error("4.9 Spot unblanks on open")
	}
	pinSpotKernel(t, true)
	if !unblankOnOpen {
		t.Error("6.18 Spot does not unblank on open")
	}
}
