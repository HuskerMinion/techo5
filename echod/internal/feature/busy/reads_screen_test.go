//go:build !dot && !panel

package busy

import "testing"

// Every device with a screen, the Panel app aside, runs the boot.sh whose network keeper waits on the marker, so none may
// leave it out: the 2nd gen Show 5 and the Spot once did (#1220).
func TestEveryScreenDeviceKeepsTheMarker(t *testing.T) {
	if !keepsMarker() {
		t.Error("this build keeps no marker")
	}
}
