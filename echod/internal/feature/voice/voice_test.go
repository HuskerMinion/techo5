package voice

import (
	"path/filepath"
	"slices"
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

// Home Assistant shows a word the device put in place of the chosen one only once it has connected again,
// so the choice asks for that; a choice that runs as asked, or a second word left out, does not.
func TestAnotherWordThanChosenReconnects(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	asked := 0
	was := reconnectNow
	reconnectNow = func() { asked++ }
	t.Cleanup(func() { reconnectNow = was })

	const missing = "vendor_alexa"
	v := &Voice{vs: &esphome.VoiceSatellite{}}
	v.OnWakeWord(func(ids []string) []string {
		var left []string
		for _, id := range ids {
			if id != missing {
				left = append(left, id)
			}
		}
		if len(ids) > 0 && len(left) == 0 {
			left = []string{wake.DefaultModel}
		}
		return left
	}, func() {})

	for _, tc := range []struct {
		ids  []string
		want int
	}{
		{[]string{missing}, 1},
		{[]string{"hey_jarvis", missing}, 0},
		{[]string{"hey_jarvis"}, 0},
		{nil, 0},
	} {
		asked = 0
		v.vs.OnSetActiveWakeWords(tc.ids)
		if asked != tc.want {
			t.Errorf("chose %v, running %v: asked to reconnect %d times, want %d", tc.ids, v.ActiveWakeWords(), asked, tc.want)
		}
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

// A fresh device never falls back to the vendor engine's word: that would copy Amazon's engine from
// Fire OS without the owner choosing it.
func TestFallbackSkipsTheVendorWord(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	vendor := wake.Model{ID: wake.VendorPrefix + "alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}
	if got := activeWakeWords([]wake.Model{vendor, {ID: "hey_jarvis", Phrase: "jarvis"}}, wakeword.Slots); len(got) != 1 || got[0] != "hey_jarvis" {
		t.Errorf("fallback = %v, want hey_jarvis", got)
	}
	if got := activeWakeWords([]wake.Model{vendor}, wakeword.Slots); len(got) != 0 {
		t.Errorf("fallback with only the vendor word = %v, want none", got)
	}
}

// Choosing the second slot's word on the device has the two change places: the first is still listened for,
// rather than gone from the device and from Home Assistant (#1326).
func TestChoosingTheSecondWakeWordKeepsTheFirst(t *testing.T) {
	both := []string{"hey_jarvis", "okay_nabu"}
	for name, tc := range map[string]struct {
		saved, active []string
		calls         string
		choose        string
		want          []string
	}{
		"the second word":                        {both, both, "", "okay_nabu", []string{"okay_nabu", "hey_jarvis"}},
		"the second word, whose slot calls":      {both, both, "Anna", "okay_nabu", []string{"okay_nabu"}},
		"the second word, not running":           {both, both[:1], "", "okay_nabu", []string{"okay_nabu"}},
		"the second word, neither running":       {both, nil, "", "okay_nabu", []string{"okay_nabu"}},
		"the second word, beside a stand-in":     {[]string{"addon_gone_x", "okay_nabu"}, both, "", "okay_nabu", []string{"okay_nabu"}},
		"the second word, the first an add-on's": {[]string{"addon_w_alexa", "okay_nabu"}, []string{"addon_w_alexa", "okay_nabu"}, "", "okay_nabu", []string{"okay_nabu", "addon_w_alexa"}},
		"the second word, an add-on's":           {[]string{"okay_nabu", "addon_w_alexa"}, []string{"okay_nabu", "addon_w_alexa"}, "", "addon_w_alexa", []string{"addon_w_alexa", "okay_nabu"}},
		"the word in both slots":                 {[]string{"okay_nabu", "okay_nabu"}, []string{"okay_nabu", "okay_nabu"}, "", "okay_nabu", []string{"okay_nabu"}},
		"the first word again":                   {both, both, "", "hey_jarvis", both},
		"a third word":                           {both, both, "", "alexa", []string{"alexa", "okay_nabu"}},
		"another word, with one":                 {both[:1], both[:1], "", "okay_nabu", []string{"okay_nabu"}},
	} {
		t.Run(name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			wake.Lib().SetAddonWords([]wake.Model{{ID: "addon_w_alexa", Phrase: "Alexa (W)", Kind: wake.KindAddon, Addon: "w"}})
			t.Cleanup(func() { wake.Lib().SetAddonWords(nil) })
			owner := map[string]string{"addon_w_alexa": "w", "addon_gone_x": "gone"}
			for slot, id := range tc.saved {
				if err := config.Set().Wake(slot).Choice(id, owner[id]); err != nil {
					t.Fatal(err)
				}
			}
			if err := config.Set().Wake(1).CallContact(tc.calls); err != nil {
				t.Fatal(err)
			}
			v := &Voice{vs: &esphome.VoiceSatellite{ActiveWakeWords: tc.active}}
			v.OnWakeWord(func(ids []string) []string { return ids }, func() {})

			v.ChooseWakeWord(tc.choose)

			var saved []string
			for _, w := range config.Get().Wake.Slots(wakeword.Slots) {
				if w.ID != "" {
					saved = append(saved, w.ID)
				}
				if w.Addon != owner[w.ID] {
					t.Errorf("%s saved as the word of add-on %q, want %q", w.ID, w.Addon, owner[w.ID])
				}
			}
			if got := v.ActiveWakeWords(); !slices.Equal(got, tc.want) || !slices.Equal(saved, tc.want) {
				t.Errorf("listening for %v and saved %v, want %v", got, saved, tc.want)
			}
		})
	}
}

// The first word never comes into a second slot whose words go to a provider or an add-on: that was chosen for
// the other word, and nobody is asked again.
func TestChoosingTheSecondWakeWordSendsTheFirstNowhere(t *testing.T) {
	for name, answers := range map[string]func() error{
		"realtime voice": func() error { return config.Set().Wake(1).Realtime(true) },
		"an add-on":      func() error { return config.Set().Wake(1).Talk("chat") },
	} {
		t.Run(name, func(t *testing.T) {
			config.Use(filepath.Join(t.TempDir(), "state.json"))
			both := []string{"hey_jarvis", "okay_nabu"}
			for slot, id := range both {
				if err := config.Set().Wake(slot).Choice(id, ""); err != nil {
					t.Fatal(err)
				}
			}
			if err := answers(); err != nil {
				t.Fatal(err)
			}
			v := &Voice{vs: &esphome.VoiceSatellite{ActiveWakeWords: both}}
			v.OnWakeWord(func(ids []string) []string { return ids }, func() {})
			v.ChooseWakeWord("okay_nabu")
			if got := config.Get().Wake.Slot(1).ID; got != "" {
				t.Errorf("the second slot has %q", got)
			}
			if got := v.ActiveWakeWords(); !slices.Equal(got, []string{"okay_nabu"}) {
				t.Errorf("listening for %v", got)
			}
		})
	}
}
