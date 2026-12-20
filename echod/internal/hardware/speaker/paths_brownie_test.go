//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"fmt"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// Without the unit's file the Echo Dot 4th gen chooses its volume EQ by its own row's levels, not the
// Echo Dot 5th gen's: step 15 is level 61, the bucket up to 70.
func TestTheDot4HasBuiltInLevels(t *testing.T) { builtInLevelsAre(t, 0.61) }

// Playback opens at eTDM2's 96 kHz with both DL2 interconnect switches routed on every open.
func TestTheDot4PlaysAt96kHzAndRoutesDL2OnOpen(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone} {
		f := formatFor(out)
		if f.rate != 96000 || f.bits != Bits {
			t.Errorf("%s: %d Hz, %d bits", out, f.rate, f.bits)
		}
		on := map[string]bool{}
		for _, c := range f.open {
			on[c.name] = c.level == 1
		}
		if !on["O04 I40 Switch"] || !on["O05 I41 Switch"] {
			t.Errorf("%s: DL2 is not routed into eTDM2 on open: %+v", out, f.open)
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
			"Master TAS5805m Playback Volume A": 255,
		})
		if !applyTo(m, initSequence) {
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
			"Speaker Safe Mode A": 1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"DC Blocker Switch A": 1,
			"Ramp Up Switch A":    1,
		})
		if !applyTo(m, initSequence) {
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
