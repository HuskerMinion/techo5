//go:build dot || panel

package busy

import "testing"

// No boot script reads the marker here, and on the Panel (Android) writing it would fail each time.
func TestNoMarkerWhereNothingReadsIt(t *testing.T) {
	if keepsMarker() {
		t.Error("this build keeps a marker nothing reads")
	}
}
