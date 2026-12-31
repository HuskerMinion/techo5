package wifi

import (
	"os"
	"path/filepath"
	"testing"
)

// The flag stays while anyone holds it: the Wi-Fi page closing during a sign-in hotspot leaves it, and
// it goes once the last holder lets go.
func TestSetupFlagHeldByEach(t *testing.T) {
	saved := setupFlag
	setupFlag = filepath.Join(t.TempDir(), "wifi-setup")
	t.Cleanup(func() { setupFlag = saved })
	there := func() bool { _, err := os.Stat(setupFlag); return err == nil }

	SettingUp(true)
	Hold("portal", true)
	SettingUp(false)
	if !there() {
		t.Fatal("the flag went while the hotspot still held it")
	}
	Hold("portal", false)
	if there() {
		t.Fatal("the flag stayed after the last holder let go")
	}
	SettingUp(false) // letting go of nothing changes nothing
	if there() {
		t.Fatal("the flag came back")
	}
}

// Paused goes by the flag Pause leaves for the boot scripts.
func TestPausedGoesByTheQuietFlag(t *testing.T) {
	saved := quietFlag
	quietFlag = filepath.Join(t.TempDir(), "wifi-quiet")
	t.Cleanup(func() { quietFlag = saved })
	if Paused() {
		t.Error("paused with no flag")
	}
	if err := os.WriteFile(quietFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !Paused() {
		t.Error("not paused with the flag there")
	}
}

// The end of a pause takes the mark away even with no supplicant to tell: what would start a new one
// keeps off while it is there.
func TestResumeWithoutASupplicantTakesTheMarkAway(t *testing.T) {
	saved := quietFlag
	quietFlag = filepath.Join(t.TempDir(), "wifi-quiet")
	t.Cleanup(func() { quietFlag = saved })
	t.Setenv("PATH", t.TempDir()) // no wpa_cli answers
	if err := os.WriteFile(quietFlag, []byte("1"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Resume(t.Context()); err == nil {
		t.Error("no error, so nobody asks again")
	}
	if Paused() {
		t.Error("still marked as off the network on purpose")
	}
}
