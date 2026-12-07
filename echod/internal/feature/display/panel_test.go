//go:build panel

package display

import (
	"fmt"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/firmware"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// No app serves the screen in a test: every backlight and frame would wait out the whole dial.
func init() { panelscreen.DialWait = 0 }

// A panel's app updates it: the Updates row is a button only, with no Stable or Dev to pick.
func TestThePanelsUpdatesRowIsOnlyAButton(t *testing.T) {
	for _, r := range generalRows(sheetView{st: settings{version: "v0.1.1"}, now: time.Now()}) {
		if r.id != "updates" {
			continue
		}
		if r.kind != ctlButton || r.value != "" {
			t.Errorf("updates row: kind %v, value %q; want a button with no channel", r.kind, r.value)
		}
		return
	}
	t.Fatal("no Updates row")
}

// Android turning the app's update down is said in the Updates row: the reason, or for the verifier's
// refusal (Meta's app verifier on a Portal), where to read how to switch it off.
func TestThePanelsUpdatesRowSaysAnInstallFailed(t *testing.T) {
	sub := func() string {
		for _, r := range generalRows(sheetView{st: settings{version: "v0.1.1"}, now: time.Now()}) {
			if r.id == "updates" {
				return r.sub
			}
		}
		t.Fatal("no Updates row")
		return ""
	}
	restore := firmware.FailForTests("INSTALL_FAILED_INSUFFICIENT_STORAGE")
	defer restore()
	if got, want := sub(), fmt.Sprintf(tr("update_install_failed"), "INSTALL_FAILED_INSUFFICIENT_STORAGE"); got != want {
		t.Errorf("updates row after a failed install says %q, want %q", got, want)
	}
	firmware.FailForTests("INSTALL_FAILED_VERIFICATION_FAILURE")
	if got, want := sub(), tr("update_install_failed_verifier"); got != want {
		t.Errorf("updates row after the verifier's refusal says %q, want %q", got, want)
	}
}
