//go:build linux && dot

package btaudio

import (
	"context"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
)

// On Echo Dot 4th gen (brownie), Secure Connections is offered on Amazon's 32-bit 4.9 kernel (arm,
// btbridge over /dev/stpbt) and forced fixed-off on TECHO5's 64-bit mainline 6.18 kernel (arm64,
// MT7663 on btmtksdio). Other Dot builds stay unaffected by arm64.
func TestSecureConnectionsBrownie49VsMainline618(t *testing.T) {
	if layout.Churro() || layout.Lidar() {
		t.Skip("the Echo Pop and the Echo Plus 2nd gen have Secure Connections off for good")
	}
	oldArch := brownieArch
	t.Cleanup(func() { brownieArch = oldArch })

	brownieArch = "arm"
	if isBrownieMainline() {
		t.Fatal("isBrownieMainline() = true on arm")
	}
	if secureConnFixedOff() {
		t.Fatal("secureConnFixedOff() = true on arm Dot")
	}
	if !layout.OnAndroid() && !secureConnHere() {
		t.Fatal("secureConnHere() = false on Linux arm Dot")
	}

	brownieArch = "arm64"
	if got := isBrownieMainline(); got != layout.Brownie() {
		t.Fatalf("isBrownieMainline() on arm64 = %v, want %v (Brownie=%v)", got, layout.Brownie(), layout.Brownie())
	}
	if layout.Brownie() {
		if !secureConnFixedOff() {
			t.Fatal("secureConnFixedOff() = false on arm64 brownie")
		}
		if secureConnHere() {
			t.Fatal("secureConnHere() = true on arm64 brownie")
		}
		c := &fakeController{supported: true, on: true, powered: true}
		if changed, err := testSC(c).apply(context.Background(), true); !changed || err != nil || c.on {
			t.Fatalf("arm64 brownie did not force Secure Connections off: changed=%v err=%v on=%v cmds=%q",
				changed, err, c.on, c.commands())
		}
	} else {
		if secureConnFixedOff() {
			t.Fatal("secureConnFixedOff() = true on non-brownie Dot")
		}
	}
}
