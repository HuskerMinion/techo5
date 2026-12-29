//go:build !dot && !spot && !panel

package layout

import (
	"fmt"
	"testing"
)

// The Lenovo Smart Display 8 is read from TECHO5's device tree for it; the ThinkSmart View's, which
// also says apq8053, is still the ThinkSmart.
func TestTheSmartDisplayIsReadFromTheDeviceTree(t *testing.T) {
	const gone = "/nonexistent/amazon-gating"
	for _, c := range []struct {
		name       string
		compatible []string
		want       string
	}{
		{"TECHO5's tree", []string{"lenovo,sd-8501f", "qcom,apq8053", "qcom,msm8953"}, boardAmber},
		{"the ThinkSmart's mainline tree", []string{"lenovo,cd-18781y", "qcom,apq8053", "qcom,msm8953"}, boardThinkSmart},
		{"only the SoC", []string{"qcom,apq8053"}, boardCronos},
	} {
		if got := showBoard("quiet loglevel=0", gone, c.compatible); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// The MAC made from the CID is stable, locally administered and unicast, and differs from the
// ThinkSmart View's for the same CID; anything but a CID gives none.
func TestTheSmartDisplayMACComesFromTheCID(t *testing.T) {
	const cid = "150100444836414202a1b2c3d4e5f600"
	a, ok := amberMAC(cid)
	if !ok || len(a) != 17 {
		t.Fatalf("amberMAC = %q, %v", a, ok)
	}
	if b, _ := amberMAC(" " + cid + "\n"); b != a {
		t.Errorf("not stable: %q, %q", a, b)
	}
	var first int
	fmt.Sscanf(a[:2], "%x", &first)
	if first&0x03 != 0x02 {
		t.Errorf("%s is not locally administered unicast", a)
	}
	if ts, _ := thinkSmartMAC(cid); ts == a {
		t.Errorf("the same as the ThinkSmart View's: %s", a)
	}
	for _, bad := range []string{"", "xyz", cid[:30]} {
		if m, ok := amberMAC(bad); ok {
			t.Errorf("amberMAC(%q) = %q", bad, m)
		}
	}
}
