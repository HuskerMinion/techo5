//go:build dot && cannoli && brownie

package speaker

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// Without the unit's file the Echo Dot 4th gen chooses its volume EQ by its own row's levels, not the
// Echo Dot 5th gen's: step 15 is level 61, the bucket up to 70.
func TestTheDot4HasBuiltInLevels(t *testing.T) { builtInLevelsAre(t, 0.61) }

// The speaker opens at eTDM2's 96 kHz with DL2 routed into it on every open, and not into the jack's codec.
func TestTheDot4PlaysAt96kHzAndRoutesDL2OnOpen(t *testing.T) {
	f := formatFor(OutputSpeaker)
	if f.rate != 96000 || f.bits != Bits {
		t.Errorf("speaker: %d Hz, %d bits", f.rate, f.bits)
	}
	brownieRoutes(t, f.open, 1, 0)
}

// The jack's codec stops at 48 kHz, and eTDM2 is fixed at 96, so one is routed without the other.
func TestTheDot4JackPlaysAt48kHz(t *testing.T) {
	f := formatFor(OutputHeadphone)
	if f.rate != 48000 || f.bits != Bits {
		t.Errorf("jack: %d Hz, %d bits", f.rate, f.bits)
	}
	brownieRoutes(t, f.open, 0, 1)
}

func brownieRoutes(t *testing.T, open []kctl, speaker, jack int32) {
	t.Helper()
	got := map[string]int32{}
	for _, c := range open {
		got[c.name] = c.level
	}
	for name, want := range map[string]int32{
		"O04 I40 Switch": speaker, "O05 I41 Switch": speaker, "O20 I40 Switch": jack, "O21 I41 Switch": jack,
	} {
		if v, ok := got[name]; !ok || v != want {
			t.Errorf("%s = %d (written %v), want %d", name, v, ok, want)
		}
	}
}

// Fire OS's headphone path: the line-out amplifier on, then its mute off; leaving it, the mute first.
func TestTheDot4JackPathOrder(t *testing.T) {
	order := func(what string, seq []kctl, want ...kctl) {
		t.Helper()
		if !reflect.DeepEqual(seq, want) {
			t.Errorf("%s: %+v, want %+v", what, seq, want)
		}
	}
	on, mute := "LineOut_Enable", "LineOut_Mute"
	order("jack", pathSequence[OutputHeadphone],
		kctl{name: "LineOut_Gain_Enable", level: 0}, kctl{name: on, level: 1}, kctl{name: mute, level: 0})
	order("speaker", pathSequence[OutputSpeaker], kctl{name: mute, level: 1}, kctl{name: on, level: 0})
	order("off", headphoneOff, kctl{name: mute, level: 1}, kctl{name: on, level: 0})
}

// initSequence runs after the stream is open, so a route of either output in it would undo the format's:
// started with a plug in, the speaker played and the jack was silent (measured 2026-12-17).
func TestTheDot4InitLeavesTheRoutesToTheFormat(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		for _, r := range formatFor(out).open {
			for _, c := range initSequence {
				if c.name == r.name {
					t.Errorf("initSequence writes %s, which is the %s format's", c.name, out)
				}
			}
		}
	}
}

func TestTheDot4DetectsTheJack(t *testing.T) {
	old := jackState
	t.Cleanup(func() { jackState = old })
	jackState = filepath.Join(t.TempDir(), "accdet_plugged")
	if DetectOutput() != OutputSpeaker {
		t.Error("no switch to read is not the speaker")
	}
	for in, want := range map[string]Output{"0\n": OutputSpeaker, "1\n": OutputHeadphone, "": OutputSpeaker} {
		if err := os.WriteFile(jackState, []byte(in), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := DetectOutput(); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

type brownieFakeMixer struct {
	controls map[string]int64
	written  map[string]uint32
}

func newBrownieFakeMixer(controls map[string]int64) *brownieFakeMixer {
	return &brownieFakeMixer{controls: controls, written: map[string]uint32{}}
}

func (f *brownieFakeMixer) Find(name string) (alsa.Control, error) {
	maxVal, ok := f.controls[name]
	if !ok {
		return alsa.Control{}, alsa.ErrNoControl
	}
	return alsa.Control{Name: name, Max: maxVal}, nil
}

func (f *brownieFakeMixer) SetEnum(name, _ string) error {
	if _, ok := f.controls[name]; !ok {
		return alsa.ErrNoControl
	}
	return nil
}

func (f *brownieFakeMixer) SetBytes(name string, _ []byte) error {
	if _, ok := f.controls[name]; !ok {
		return alsa.ErrNoControl
	}
	return nil
}

func (f *brownieFakeMixer) SetInt(name string, v uint32) error {
	maxVal, ok := f.controls[name]
	if !ok {
		return alsa.ErrNoControl
	}
	if int64(v) > maxVal {
		return fmt.Errorf("%s: value %d exceeds max %d", name, v, maxVal)
	}
	f.written[name] = v
	return nil
}

// Init and speaker path mixer sequences route DL2 on both TAS5805M and MAX98396 Echo Dot 4th gen
// boards without touching amplifier volume or clearing "Speaker Safe Mode A" (handled with verified
// readback in amp_brownie.go on MAX98396 units).
func TestTheDot4MixerPathsForBothRevisions(t *testing.T) {
	t.Run("tas5805m", func(t *testing.T) {
		m := newBrownieFakeMixer(map[string]int64{
			"O04 I40 Switch":                    1,
			"O05 I41 Switch":                    1,
			"O04 I20 Switch":                    1,
			"O05 I21 Switch":                    1,
			"LineOut_Mute":                      1,
			"LineOut_Enable":                    1,
			"Master TAS5805m Playback Volume A": 255,
		})
		if !applyTo(m, speakerFormat.open) || !applyTo(m, initSequence) {
			t.Fatal("initSequence failed on TAS5805M brownie")
		}
		if m.written["O04 I40 Switch"] != 1 || m.written["O05 I41 Switch"] != 1 {
			t.Errorf("DL2 switches not enabled: %+v", m.written)
		}
		if v, ok := m.written["O04 I20 Switch"]; !ok || v != 0 {
			t.Errorf("O04 I20 Switch = %d (written=%v), want 0", v, ok)
		}
		if v, ok := m.written["O05 I21 Switch"]; !ok || v != 0 {
			t.Errorf("O05 I21 Switch = %d (written=%v), want 0", v, ok)
		}
		if !applyTo(m, pathSequence[OutputSpeaker]) {
			t.Fatal("speaker path failed on TAS5805M brownie")
		}
		if _, touched := m.written["Master TAS5805m Playback Volume A"]; touched {
			t.Errorf("TAS5805M volume was touched unexpectedly: %d", m.written["Master TAS5805m Playback Volume A"])
		}
	})

	t.Run("max98396", func(t *testing.T) {
		m := newBrownieFakeMixer(map[string]int64{
			"O04 I40 Switch":      1,
			"O05 I41 Switch":      1,
			"O04 I20 Switch":      1,
			"O05 I21 Switch":      1,
			"LineOut_Mute":        1,
			"LineOut_Enable":      1,
			"Speaker Safe Mode A": 1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"DC Blocker Switch A": 1,
			"Ramp Up Switch A":    1,
		})
		if !applyTo(m, speakerFormat.open) || !applyTo(m, initSequence) {
			t.Fatal("initSequence failed on MAX98396 brownie")
		}
		if m.written["O04 I40 Switch"] != 1 || m.written["O05 I41 Switch"] != 1 {
			t.Errorf("DL2 switches not enabled: %+v", m.written)
		}
		if !applyTo(m, pathSequence[OutputSpeaker]) {
			t.Fatal("speaker path failed on MAX98396 brownie")
		}
		for _, ctl := range []string{
			"Speaker Safe Mode A",
			"Speaker Volume A",
			"Digital Volume A",
			"DC Blocker Switch A",
			"Ramp Up Switch A",
		} {
			if v, touched := m.written[ctl]; touched {
				t.Errorf("init/path sequence touched MAX98396 control %q = %d; amp_brownie.go owns it", ctl, v)
			}
		}
	})
}
