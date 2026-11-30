//go:build dot

package portal

import "testing"

// Every Dot has the notice; the builds of the Dots that open the hotspot have its clips, every one the flow
// says.
func TestDotClips(t *testing.T) {
	if _, ok := clipSamples(clipNotice); !ok {
		t.Error("no notice")
	}
	hotspot := []string{clipOffer, clipStarted, clipName, clipDash, clipPassword, clipAgain, clipOnline, clipTime,
		clipStopped, clipFailed, clipBluetooth}
	for _, r := range "0123456789abcdef" {
		hotspot = append(hotspot, charClip(r))
	}
	donut := hasHotspotClips()
	for _, c := range hotspot {
		if _, ok := clipSamples(c); ok != donut {
			t.Errorf("%s: there %v, on a build with the hotspot's clips %v", c, ok, donut)
		}
	}
}
