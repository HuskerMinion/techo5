package addonapi

import (
	"testing"
	"time"
)

// The device's zone tells the time as the device does, whether it is Home Assistant's POSIX rule or a
// name chosen on the device; an empty one is an error, not UTC passed off as local time.
func TestDeviceLocation(t *testing.T) {
	at := time.Date(2026, time.December, 5, 11, 22, 0, 0, time.UTC)
	loc, err := Device{TimeZone: "MST7MDT,M3.2.0,M11.1.0"}.Location()
	if err != nil {
		t.Fatal(err)
	}
	if h, name := at.In(loc).Hour(), func() string { n, _ := at.In(loc).Zone(); return n }(); h != 4 || name != "MST" {
		t.Errorf("Home Assistant's rule: %d o'clock %s, want 4 MST", h, name)
	}
	july := time.Date(2026, time.July, 5, 11, 22, 0, 0, time.UTC)
	if h := july.In(loc).Hour(); h != 5 {
		t.Errorf("Home Assistant's rule in July: %d o'clock, want 5 (MDT)", h)
	}
	if _, err := (Device{}).Location(); err == nil {
		t.Error("no time zone gave a location")
	}
	if _, err := (Device{TimeZone: "Not/AZone"}).Location(); err == nil {
		t.Error("a zone that is neither a name nor a rule gave a location")
	}
}
