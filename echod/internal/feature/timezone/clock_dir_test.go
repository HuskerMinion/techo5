//go:build !panel

package timezone

import (
	"os"
	"path/filepath"
	"testing"
)

// NTP has the clock once boot's mark is there, and not before.
func TestNTPSynced(t *testing.T) {
	was := ntpSet
	t.Cleanup(func() { ntpSet = was })
	ntpSet = filepath.Join(t.TempDir(), "ntp-set")
	if ntpSynced() {
		t.Error("synced with no mark")
	}
	if err := os.WriteFile(ntpSet, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !ntpSynced() {
		t.Error("not synced with the mark there")
	}
}

// On a mainline cronos the RTC is written only once the proven marker exists.
func TestRTCWritableNeedsMarkerOnMainline(t *testing.T) {
	if !rtcWritable(false) {
		t.Fatal("4.x must always be writable")
	}
	defer func(p string) { rtcProven = p }(rtcProven)
	rtcProven = filepath.Join(t.TempDir(), "rtc-proven")
	if rtcWritable(true) {
		t.Fatal("RTC writable without the marker")
	}
	if err := os.WriteFile(rtcProven, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if !rtcWritable(true) {
		t.Fatal("RTC not writable with the marker")
	}
}
