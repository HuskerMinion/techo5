package voice

import (
	"path/filepath"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// What a device advertises as active when nobody has touched the wake word decides whether a fresh
// install can be spoken to at all, and it must not come down to which model sorts first. A new device
// is configured for config.DefaultWakeID; without that model it falls back to the shipped model, and
// without either to whatever is installed.
func TestWakeWordsPreselectsTheDefault(t *testing.T) {
	for name, tc := range map[string]struct {
		installed []string
		want      string
	}{
		"the configured word is installed": {[]string{"hey_jarvis", config.DefaultWakeID, wake.DefaultModel}, config.DefaultWakeID},
		"the configured word sorts last":   {[]string{wake.DefaultModel, "hey_jarvis", config.DefaultWakeID}, config.DefaultWakeID},
		"only the shipped model":           {[]string{"hey_jarvis", wake.DefaultModel}, wake.DefaultModel},
		"neither is installed":             {[]string{"hey_jarvis"}, "hey_jarvis"},
		"nothing installed":                {nil, ""},
	} {
		models := make([]wake.Model, 0, len(tc.installed))
		for _, id := range tc.installed {
			models = append(models, wake.Model{ID: id, Phrase: id})
		}

		active := activeWakeWords(models, wakeword.Slots)

		switch {
		case tc.want == "":
			if len(active) != 0 {
				t.Errorf("%s: listening for %v with nothing installed", name, active)
			}
		case len(active) != 1 || active[0] != tc.want:
			t.Errorf("%s: listening for %v, want just %q", name, active, tc.want)
		}
	}
}

// "No wake word" chosen on purpose survives a restart: the default a fresh device starts with must not
// come back over it. Choosing a word again clears it.
func TestNoWakeWordStaysChosen(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	models := []wake.Model{{ID: config.DefaultWakeID, Phrase: "default"}, {ID: "hey_jarvis", Phrase: "jarvis"}}

	v := &Voice{vs: &esphome.VoiceSatellite{}}
	v.OnWakeWord(func(ids []string) []string { return ids }, func() {})

	v.vs.OnSetActiveWakeWords(nil)
	if got := activeWakeWords(models, wakeword.Slots); len(got) != 0 {
		t.Fatalf("after No wake word, a restart listens for %v", got)
	}

	v.vs.OnSetActiveWakeWords([]string{"hey_jarvis"})
	if got := activeWakeWords(models, wakeword.Slots); len(got) != 1 || got[0] != "hey_jarvis" {
		t.Fatalf("after choosing a word: %v", got)
	}
	if config.Get().Wake.NoneChosen {
		t.Error("choosing a word left No wake word recorded")
	}
}

// When slot 1 holds an offline add-on word and wake.DefaultModel is already armed in slot 2,
// fallback leaves slot 1 unarmed rather than arming an unrelated built-in word, while keeping the
// saved add-on choice untouched.
func TestOfflineAddonFallbackDoesNotArmUnrelatedWord(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Choice("addon_custom:alexa", "custom"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).Choice(wake.DefaultModel, ""); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().NoneChosen(false); err != nil {
		t.Fatal(err)
	}

	models := []wake.Model{
		{ID: "hey_jarvis", Phrase: "Hey Jarvis"},
		{ID: wake.DefaultModel, Phrase: "Okay Nabu"},
	}
	active := activeWakeWords(models, wakeword.Slots)
	if len(active) != 1 || active[0] != wake.DefaultModel {
		t.Fatalf("activeWakeWords = %v, want only [%q] (must not arm unrelated built-in word)", active, wake.DefaultModel)
	}
	sw := config.Get().Wake.Slot(0)
	if sw.ID != "addon_custom:alexa" || sw.Addon != "custom" {
		t.Fatalf("saved slot 0 changed to %+v, want offline add-on choice preserved", sw)
	}
}

// When slot 1 is showing a built-in fallback for an offline add-on word, Home Assistant echoing
// that fallback back must preserve the saved add-on choice, whereas an explicit owner choice of the
// fallback word through ChooseWakeWord (setup page or settings sheet) must save the built-in word.
func TestChooseFallbackWakeWordSticksWhileHAEchoKeepsAddon(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Wake(0).Choice("addon_custom:alexa", "custom"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).Choice("addon_other:computer", "other"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().NoneChosen(false); err != nil {
		t.Fatal(err)
	}

	v := &Voice{vs: &esphome.VoiceSatellite{ActiveWakeWords: []string{wake.DefaultModel}}}
	v.OnWakeWord(func(ids []string) []string { return ids }, func() {})

	// Home Assistant echoes slot 1's fallback word while changing slot 2: keep the saved add-on word.
	v.vs.OnSetActiveWakeWords([]string{wake.DefaultModel, "hey_jarvis"})
	if sw := config.Get().Wake.Slot(0); sw.ID != "addon_custom:alexa" || sw.Addon != "custom" {
		t.Fatalf("after HA echo, slot 0 = %+v, want saved add-on choice preserved", sw)
	}
	if sw := config.Get().Wake.Slot(1); sw.ID != "hey_jarvis" || sw.Addon != "" {
		t.Fatalf("after HA echo, slot 1 = %+v, want hey_jarvis", sw)
	}

	// Reset slot 1 to an offline add-on word too, with slot 0 showing the fallback word.
	if err := config.Set().Wake(1).Choice("addon_other:computer", "other"); err != nil {
		t.Fatal(err)
	}
	v.setActiveWakeWords([]string{wake.DefaultModel})

	// Owner explicitly chooses the fallback word through ChooseWakeWord: slot 0 saves it, while
	// slot 1's offline add-on choice stays preserved.
	v.ChooseWakeWord(wake.DefaultModel)
	if sw := config.Get().Wake.Slot(0); sw.ID != wake.DefaultModel || sw.Addon != "" {
		t.Fatalf("after explicit ChooseWakeWord, slot 0 = %+v, want %q with empty addon", sw, wake.DefaultModel)
	}
	if sw := config.Get().Wake.Slot(1); sw.ID != "addon_other:computer" || sw.Addon != "other" {
		t.Fatalf("after explicit ChooseWakeWord, slot 1 = %+v, want offline add-on choice preserved", sw)
	}
}
