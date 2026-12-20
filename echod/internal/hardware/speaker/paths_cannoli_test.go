//go:build dot && cannoli && !brownie && !churro && !laser

package speaker

import (
	"fmt"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// The Speaker gain is the MAX98396's own level, 1 dB a step from Fire OS's +14 dB, held to +6 dB over it.
func TestTheDot5SpeakerGainIsTheAmplifiers(t *testing.T) {
	if got := ampFor(0); got != ampUnity {
		t.Errorf("0 dB is level %d, not %d", got, ampUnity)
	}
	if got := ampFor(3); got != ampUnity+3 {
		t.Errorf("3 dB is level %d", got)
	}
	if got := ampFor(config.SpeakerGainMax); got > ampMax {
		t.Errorf("the most gain is level %d, past %d", got, ampMax)
	}
	if got := ampFor(-5); got != ampUnity {
		t.Errorf("a negative gain is level %d", got)
	}
	seq := withSpeakerGain(pathSequence[OutputSpeaker], OutputSpeaker, 2)
	if len(seq) != 3 ||
		seq[0].name != ampLevel || seq[0].level != ampUnity+2 ||
		seq[1].name != ampLevelMainline || seq[1].level != ampUnity+2 || seq[1].whenPresent != ampSafeModeMainline ||
		seq[2].name != tiLevel || seq[2].level != tiUnity+4 {
		t.Errorf("the speaker's path with 2 dB: %+v", seq)
	}
	for _, c := range append(seq, speakerGainControls(2)...) {
		if !c.ifPresent {
			t.Errorf("%s is written on a board without its amplifier", c.name)
		}
	}
	if pathSequence[OutputSpeaker][0].level != ampUnity || pathSequence[OutputSpeaker][1].level != ampUnity {
		t.Error("withSpeakerGain changed the path it was given")
	}
}

// One output at eTDM2's 96 kHz, opened with DL2's routes into it on, and no jack.
func TestTheDot5PlaysAtTheAmplifiersRate(t *testing.T) {
	if HasJack || HasBoth || DetectOutput() != OutputSpeaker {
		t.Error("the Dot 5 has a jack")
	}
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
	if gainForStep(OutputSpeaker, 0) != 0 || gainForStep(OutputSpeaker, VolumeSteps) != 1 {
		t.Error("the volume curve does not run from silence to unity")
	}
}

// A TAS2764 board's gain: Fire OS's +17 dB at 0 dB, half a dB a step, held to the control's top.
func TestTheDot5TAS2764GainIsItsOwn(t *testing.T) {
	if got := tiFor(0); got != tiUnity {
		t.Errorf("0 dB is level %d, not %d", got, tiUnity)
	}
	if got := tiFor(3); got != tiUnity+6 {
		t.Errorf("3 dB is level %d", got)
	}
	if got := tiFor(config.SpeakerGainMax); got != tiMax {
		t.Errorf("the most gain is level %d, not %d", got, tiMax)
	}
	var volume bool
	for _, c := range initSequence {
		if c.name == tiVolume {
			volume = c.level == tiVolumeTop && c.ifPresent && c.whenPresent == tiLevel
		}
	}
	if !volume {
		t.Error("the TAS2764's digital volume is not set to 0 dB guarded by its gain control")
	}
}

// A period of whole 384-sample frames, the tuning's limiters' own, so they take it without re-framing
// it later; the ring as long as before, and its fallback the ring the card ran before.
func TestTheDot5RingIsWholeTuningFrames(t *testing.T) {
	if period%384 != 0 {
		t.Errorf("a period of %d is not whole frames of 384", period)
	}
	if period*periods != 1024*6 {
		t.Errorf("the ring is %d frames, not the 6144 the card took before", period*periods)
	}
	if ringFallback.period*ringFallback.periods != period*periods {
		t.Errorf("the fallback ring is %d frames", ringFallback.period*ringFallback.periods)
	}
}

type fakeMixer struct {
	controls map[string]int64 // max value per control
	written  map[string]uint32
}

func newFakeMixer(controls map[string]int64) *fakeMixer {
	return &fakeMixer{controls: controls, written: map[string]uint32{}}
}

func (f *fakeMixer) Find(name string) (alsa.Control, error) {
	maxVal, ok := f.controls[name]
	if !ok {
		return alsa.Control{}, alsa.ErrNoControl
	}
	return alsa.Control{Name: name, Max: maxVal}, nil
}

func (f *fakeMixer) SetEnum(name, _ string) error {
	if _, ok := f.controls[name]; !ok {
		return alsa.ErrNoControl
	}
	return nil
}

func (f *fakeMixer) SetBytes(name string, _ []byte) error {
	if _, ok := f.controls[name]; !ok {
		return alsa.ErrNoControl
	}
	return nil
}

func (f *fakeMixer) SetInt(name string, v uint32) error {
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

// Mainline MAX98396 and TI TAS2764 both expose "Speaker Volume" with different ranges (0..17 vs 0..201).
// Verify initSequence, path routing, and gain updates target only the fitted codec on 5.4 and 6.12.
func TestTheDot5MainlineMAX98396AndTAS2764DoNotCollide(t *testing.T) {
	t.Run("mainline_max98396", func(t *testing.T) {
		m := newFakeMixer(map[string]int64{
			"O04 I40 Switch":   1,
			"O05 I41 Switch":   1,
			"O04 I20 Switch":   1,
			"O05 I21 Switch":   1,
			"Speaker Volume":   17,
			"Digital Volume":   127,
			"Safe Mode Switch": 1,
		})
		if !applyTo(m, initSequence) {
			t.Fatal("initSequence failed on mainline MAX98396")
		}
		if v, ok := m.written["Safe Mode Switch"]; !ok || v != 0 {
			t.Errorf("Safe Mode Switch = %d (written=%v), want 0", v, ok)
		}
		if _, touched := m.written["Speaker Volume"]; touched {
			t.Errorf("initSequence touched mainline MAX98396 Speaker Volume (%d)", m.written["Speaker Volume"])
		}
		if !applyTo(m, withSpeakerGain(pathSequence[OutputSpeaker], OutputSpeaker, 3)) {
			t.Fatal("path withSpeakerGain failed on mainline MAX98396")
		}
		if got := m.written["Speaker Volume"]; got != uint32(ampUnity+3) {
			t.Errorf("path Speaker Volume = %d, want %d", got, ampUnity+3)
		}
		if !applyTo(m, speakerGainControls(5)) {
			t.Fatal("speakerGainControls failed on mainline MAX98396")
		}
		if got := m.written["Speaker Volume"]; got != uint32(ampUnity+5) {
			t.Errorf("gain Speaker Volume = %d, want %d", got, ampUnity+5)
		}
	})

	t.Run("vendor_max98396", func(t *testing.T) {
		m := newFakeMixer(map[string]int64{
			"O04 I40 Switch":      1,
			"O05 I41 Switch":      1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"Speaker Safe Mode A": 1,
		})
		if !applyTo(m, initSequence) {
			t.Fatal("initSequence failed on vendor 5.4 MAX98396")
		}
		if v, ok := m.written["Speaker Safe Mode A"]; !ok || v != 0 {
			t.Errorf("Speaker Safe Mode A = %d (written=%v), want 0", v, ok)
		}
		if !applyTo(m, withSpeakerGain(pathSequence[OutputSpeaker], OutputSpeaker, 2)) {
			t.Fatal("path withSpeakerGain failed on vendor 5.4 MAX98396")
		}
		if got := m.written["Speaker Volume A"]; got != uint32(ampUnity+2) {
			t.Errorf("Speaker Volume A = %d, want %d", got, ampUnity+2)
		}
	})

	t.Run("tas2764", func(t *testing.T) {
		m := newFakeMixer(map[string]int64{
			"O04 I40 Switch":  1,
			"O05 I41 Switch":  1,
			"Speaker Volume":  201,
			"Amp Gain Volume": 20,
		})
		if !applyTo(m, initSequence) {
			t.Fatal("initSequence failed on TI TAS2764")
		}
		if got := m.written["Speaker Volume"]; got != tiVolumeTop {
			t.Errorf("init Speaker Volume = %d, want %d", got, tiVolumeTop)
		}
		if !applyTo(m, withSpeakerGain(pathSequence[OutputSpeaker], OutputSpeaker, 3)) {
			t.Fatal("path withSpeakerGain failed on TI TAS2764")
		}
		if got := m.written["Amp Gain Volume"]; got != uint32(tiUnity+6) {
			t.Errorf("Amp Gain Volume = %d, want %d", got, tiUnity+6)
		}
		if got := m.written["Speaker Volume"]; got != tiVolumeTop {
			t.Errorf("path overwrote TAS2764 Speaker Volume to %d, want %d", got, tiVolumeTop)
		}
		if !applyTo(m, speakerGainControls(4)) {
			t.Fatal("speakerGainControls failed on TI TAS2764")
		}
		if got := m.written["Amp Gain Volume"]; got != uint32(tiMax) {
			t.Errorf("gain Amp Gain Volume = %d, want %d", got, tiMax)
		}
		if got := m.written["Speaker Volume"]; got != tiVolumeTop {
			t.Errorf("gain overwrote TAS2764 Speaker Volume to %d, want %d", got, tiVolumeTop)
		}
	})
}

// Runtime SetSpeakerGain via setPathGain must honor whenPresent so changing speaker gain on a
// TAS2764 board never writes to its inverted digital "Speaker Volume" control.
func TestSetPathGainHonorsWhenPresent(t *testing.T) {
	t.Run("tas2764", func(t *testing.T) {
		m := newFakeMixer(map[string]int64{
			"Speaker Volume":  201,
			"Amp Gain Volume": 20,
		})
		was := heldPathMixer
		heldPathMixer = func(*Player) pathGainMixer { return m }
		t.Cleanup(func() { heldPathMixer = was })

		p := &Player{out: OutputSpeaker}
		if err := p.SetSpeakerGain(3); err != nil {
			t.Fatal(err)
		}
		if got := m.written["Amp Gain Volume"]; got != uint32(tiUnity+6) {
			t.Errorf("Amp Gain Volume = %d, want %d", got, tiUnity+6)
		}
		if v, touched := m.written["Speaker Volume"]; touched {
			t.Errorf("setPathGain overwrote TAS2764 Speaker Volume to %d", v)
		}
	})

	t.Run("mainline_max98396", func(t *testing.T) {
		m := newFakeMixer(map[string]int64{
			"Speaker Volume":   17,
			"Safe Mode Switch": 1,
		})
		was := heldPathMixer
		heldPathMixer = func(*Player) pathGainMixer { return m }
		t.Cleanup(func() { heldPathMixer = was })

		p := &Player{out: OutputSpeaker}
		if err := p.SetSpeakerGain(4); err != nil {
			t.Fatal(err)
		}
		if got := m.written["Speaker Volume"]; got != uint32(ampUnity+4) {
			t.Errorf("MAX98396 Speaker Volume = %d, want %d", got, ampUnity+4)
		}
	})
}

// Without the unit's file the Echo Dot 5th gen still chooses its volume EQ by its own row's levels,
// not by the step's share of the dial: step 15 is level 73, the bucket up to 80 rather than 50.
func TestTheDot5HasBuiltInLevels(t *testing.T) { builtInLevelsAre(t, 0.73) }
