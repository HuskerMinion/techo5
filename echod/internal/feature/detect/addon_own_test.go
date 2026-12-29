package detect

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// An add-on's report opens no turn that an add-on would answer, itself or another, whatever the slot still
// holds as the settings change.
func TestAnAddonOpensNoTurnAnAddonAnswers(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	d, _ := newAddonDetectRig(t)
	d.lib.SetAddonWords([]wake.Model{{ID: "addon_w_alexa", Phrase: "Alexa (Wake)", Kind: wake.KindAddon, Addon: "w"}})
	d.load([]string{"addon_w_alexa"})
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	no := func() bool { return false }
	d.addonGates = &addonWakeGates{
		now: func() time.Time { return now }, muted: no, softwareCut: no, listening: no, turnOpen: no,
		canAnswer:  func(int) bool { return true },
		phoneState: func() phone.State { return phone.State{Phase: phone.Idle} },
		farEnd:     no, nearOverEcho: no, talkBack: no, ringing: no, takes: no, stopHang: no,
		commands:    func() int { return 0 },
		wakeCrossed: func(int, float64, float64, time.Time, uint64, bool) uint64 { return 1 },
		trigger:     func(int, time.Time, uint64, bool, func(func())) {},
	}
	talk := func(addon string) {
		t.Helper()
		if err := config.Set().Wake(0).Talk(addon); err != nil {
			t.Fatal(err)
		}
	}
	for _, addon := range []string{"w", "other"} {
		talk(addon)
		if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 0 || reason == "" {
			t.Errorf("it opened a turn %q answers: %d, %q", addon, slot, reason)
		}
	}
	// The refused reports used nothing up: the same one opens the usual assistant's turn.
	talk("")
	if slot, reason := d.ReportAddonWake("w", "addon_w_alexa", 0.9, 0.5, now, 1000); slot != 1 {
		t.Errorf("the usual assistant's turn: %d, %q", slot, reason)
	}
}
