//go:build dot && !donut && !cannoli && !lidar

package portal

import "testing"

// The Dot 2's hotspot only on Amazon's 3.18 kernel with patch 0050's marker: not without it (the panic),
// and not on the Echo 2nd gen's Linux 6.1.
func TestGen2Ready(t *testing.T) {
	for _, c := range []struct {
		release, marker string
		want            bool
	}{
		{"3.18.19-bt\n", "Y\n", true},
		{"3.18.19-bt\n", "", false},
		{"3.18.19-bt\n", "N\n", false},
		{"6.1.115-libreecho\n", "Y\n", false},
		{"", "Y\n", false},
	} {
		if got := gen2Ready(c.release, c.marker); got != c.want {
			t.Errorf("%q %q: %v", c.release, c.marker, got)
		}
	}
	if deviceAP() != (apWay{iface: p2pAP, supplicant: true}) {
		t.Errorf("the Dot 2's way: %+v", deviceAP())
	}
}
