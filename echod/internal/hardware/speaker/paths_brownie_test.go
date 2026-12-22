//go:build dot && cannoli && brownie && !laser

package speaker

import (
	"errors"
	"fmt"
	"math"
	"reflect"
	"runtime"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/alsa"
)

// Without the unit's file the Echo Dot 4th gen chooses its volume EQ by its own row's levels, not the
// Echo Dot 5th gen's: step 15 is level 61, the bucket up to 70.
func TestTheDot4HasBuiltInLevels(t *testing.T) { builtInLevelsAre(t, 0.61) }

// On 6.18 there is one format for every output: GASRC3 converts for the jack.
func TestTheDot4PlaysAt96kHzOnMainline(t *testing.T) {
	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })
	brownieArch = "arm64"
	for _, out := range []Output{OutputSpeaker, OutputHeadphone, OutputBoth} {
		f := formatFor(out)
		if f.rate != 96000 || f.bits != Bits || !reflect.DeepEqual(f.open, brownieDL2Route) {
			t.Errorf("%s: %+v", out, f)
		}
	}
	brownieArch = "arm"
	if formatFor(OutputHeadphone).rate != 48000 {
		t.Error("on 4.9 the jack does not play at 48 kHz")
	}
}

type brownieMixerOp struct {
	name  string
	intV  uint32
	enumV string
	isInt bool
}

type brownieFakeMixer struct {
	controls    map[string]int64
	written     map[string]uint32
	writtenEnum map[string]string
	ops         []brownieMixerOp
}

func newBrownieFakeMixer(controls map[string]int64) *brownieFakeMixer {
	return &brownieFakeMixer{
		controls:    controls,
		written:     map[string]uint32{},
		writtenEnum: map[string]string{},
	}
}

func (f *brownieFakeMixer) Find(name string) (alsa.Control, error) {
	maxVal, ok := f.controls[name]
	if !ok {
		return alsa.Control{}, alsa.ErrNoControl
	}
	return alsa.Control{Name: name, Max: maxVal}, nil
}

func (f *brownieFakeMixer) SetEnum(name, v string) error {
	if _, ok := f.controls[name]; !ok {
		return alsa.ErrNoControl
	}
	f.writtenEnum[name] = v
	f.ops = append(f.ops, brownieMixerOp{name: name, enumV: v})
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
	f.ops = append(f.ops, brownieMixerOp{name: name, intV: v, isInt: true})
	return nil
}

func (f *brownieFakeMixer) opIndex(name string, val uint32) int {
	for i, op := range f.ops {
		if op.isInt && op.name == name && op.intV == val {
			return i
		}
	}
	return -1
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
			"LineOut_Mute":                      1,
			"LineOut_Enable":                    1,
		})
		if !applyTo(m, brownieSpeakerFormat49.open) || !applyTo(m, brownieInit49) {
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
		if !applyTo(m, browniePaths49[OutputSpeaker]) {
			t.Fatal("speaker path failed on TAS5805M brownie")
		}
		if _, touched := m.written["Master TAS5805m Playback Volume A"]; touched {
			t.Errorf("TAS5805M volume was touched unexpectedly: %d", m.written["Master TAS5805m Playback Volume A"])
		}
	})

	t.Run("tas5805m_mainline_6_18", func(t *testing.T) {
		m := newBrownieFakeMixer(map[string]int64{
			"O04 I40 Switch":         1,
			"O05 I41 Switch":         1,
			"O04 I20 Switch":         1,
			"O05 I21 Switch":         1,
			"Master Playback Volume": 158,
		})
		if !applyTo(m, brownieInit618) {
			t.Fatal("initSequence failed on mainline 6.18 TAS5805M brownie")
		}
		if m.written["O04 I40 Switch"] != 1 || m.written["O05 I41 Switch"] != 1 {
			t.Errorf("DL2 switches not enabled: %+v", m.written)
		}
		if got := m.written["Master Playback Volume"]; got != 110 {
			t.Errorf("initSequence Master Playback Volume = %d, want 110 (0 dB)", got)
		}
		delete(m.written, "Master Playback Volume")
		if !applyTo(m, browniePaths618[OutputSpeaker]) {
			t.Fatal("speaker path failed on mainline 6.18 TAS5805M brownie")
		}
		if got := m.written["Master Playback Volume"]; got != 110 {
			t.Errorf("speaker path Master Playback Volume = %d, want 110 (0 dB)", got)
		}
	})

	t.Run("max98396", func(t *testing.T) {
		m := newBrownieFakeMixer(map[string]int64{
			"O04 I40 Switch":      1,
			"O05 I41 Switch":      1,
			"O04 I20 Switch":      1,
			"O05 I21 Switch":      1,
			"Speaker Safe Mode A": 1,
			"LineOut_Mute":        1,
			"LineOut_Enable":      1,
			"Speaker Volume A":    17,
			"Digital Volume A":    127,
			"DC Blocker Switch A": 1,
			"Ramp Up Switch A":    1,
		})
		if !applyTo(m, brownieSpeakerFormat49.open) || !applyTo(m, brownieInit49) {
			t.Fatal("initSequence failed on MAX98396 brownie")
		}
		if m.written["O04 I40 Switch"] != 1 || m.written["O05 I41 Switch"] != 1 {
			t.Errorf("DL2 switches not enabled: %+v", m.written)
		}
		if !applyTo(m, browniePaths49[OutputSpeaker]) {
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

func TestTheDot4HasAJackAndBothOnMainline(t *testing.T) {
	want := runtime.GOARCH == "arm64"
	if !HasJack || HasBoth != want {
		t.Errorf("GOARCH=%s: HasJack=%v HasBoth=%v, want true and %v", runtime.GOARCH, HasJack, HasBoth, want)
	}
	if JackSleepPossible() != HasJack {
		t.Errorf("JackSleepPossible()=%v, want %v", JackSleepPossible(), HasJack)
	}
	if jackPoll != 500*time.Millisecond {
		t.Errorf("jackPoll = %v, want 500ms", jackPoll)
	}

	origArch := brownieArch
	t.Cleanup(func() { brownieArch = origArch })

	brownieArch = "arm"
	if brownieMainline() {
		t.Error("brownieMainline() = true on arm, want false")
	}
	brownieArch = "arm64"
	if !brownieMainline() {
		t.Error("brownieMainline() = false on arm64, want true")
	}
}

func TestTheDot4DetectOutput(t *testing.T) {
	origDetect := detectJackSwitch
	t.Cleanup(func() { detectJackSwitch = origDetect })

	detectJackSwitch = func() (bool, error) { return true, nil }
	if got := DetectOutput(); got != OutputHeadphone {
		t.Errorf("inserted: DetectOutput() = %q, want %q", got, OutputHeadphone)
	}

	detectJackSwitch = func() (bool, error) { return false, nil }
	if got := DetectOutput(); got != OutputSpeaker {
		t.Errorf("removed: DetectOutput() = %q, want %q", got, OutputSpeaker)
	}

	detectJackSwitch = func() (bool, error) { return false, errors.New("no jack switch") }
	if got := DetectOutput(); got != OutputSpeaker {
		t.Errorf("missing input device: DetectOutput() = %q, want %q", got, OutputSpeaker)
	}
}

func brownieMainline618Controls() map[string]int64 {
	return map[string]int64{
		"LineOut_Mute":           1,
		"LineOut_Enable":         1,
		"LineOut_Gain_Enable":    1,
		"GASRC3 Input Mux":       1,
		"GASRC3 Output Mux":      1,
		"O48 I40 Switch":         1,
		"O49 I41 Switch":         1,
		"O20 I38 Switch":         1,
		"O21 I39 Switch":         1,
		"O04 I40 Switch":         1,
		"O05 I41 Switch":         1,
		"O04 I20 Switch":         1,
		"O05 I21 Switch":         1,
		"Master Playback Volume": 158,
	}
}

func TestTheDot4MainlineJackRoutingOrderAndHeadphoneOff(t *testing.T) {
	t.Run("initSequence", func(t *testing.T) {
		m := newBrownieFakeMixer(brownieMainline618Controls())
		if !applyTo(m, brownieInit618) {
			t.Fatal("initSequence failed on mainline 6.18 mixer")
		}
		if m.written["LineOut_Mute"] != 1 || m.written["LineOut_Enable"] != 0 || m.written["LineOut_Gain_Enable"] != 0 {
			t.Errorf("line-out init state unexpected: %+v", m.written)
		}
		if m.writtenEnum["GASRC3 Input Mux"] != "Gasrc_2ch" || m.writtenEnum["GASRC3 Output Mux"] != "Gasrc_2ch" {
			t.Errorf("GASRC3 muxes unexpected: %+v", m.writtenEnum)
		}
		for _, sw := range []string{"O48 I40 Switch", "O49 I41 Switch", "O04 I40 Switch", "O05 I41 Switch"} {
			if m.written[sw] != 1 {
				t.Errorf("initSequence did not enable %q", sw)
			}
		}
		if m.written["Master Playback Volume"] != 110 {
			t.Errorf("Master Playback Volume = %d, want 110", m.written["Master Playback Volume"])
		}
	})

	t.Run("OutputSpeaker_enables_active_BE_before_disabling_jack_BE", func(t *testing.T) {
		m := newBrownieFakeMixer(brownieMainline618Controls())
		if !applyTo(m, browniePaths618[OutputSpeaker]) {
			t.Fatal("browniePaths618[OutputSpeaker] failed")
		}
		o04On := m.opIndex("O04 I40 Switch", 1)
		o05On := m.opIndex("O05 I41 Switch", 1)
		o20Off := m.opIndex("O20 I38 Switch", 0)
		o21Off := m.opIndex("O21 I39 Switch", 0)
		if o04On < 0 || o05On < 0 || o20Off < 0 || o21Off < 0 {
			t.Fatalf("missing expected speaker/jack BE writes: %+v", m.ops)
		}
		if max(o04On, o05On) >= min(o20Off, o21Off) {
			t.Errorf("speaker BE switches must be enabled before jack BE switches are disabled: ops=%+v", m.ops)
		}
	})

	t.Run("OutputHeadphone_enables_jack_BE_before_disabling_speaker_BE", func(t *testing.T) {
		m := newBrownieFakeMixer(brownieMainline618Controls())
		if !applyTo(m, browniePaths618[OutputHeadphone]) {
			t.Fatal("browniePaths618[OutputHeadphone] failed")
		}
		o48On := m.opIndex("O48 I40 Switch", 1)
		o49On := m.opIndex("O49 I41 Switch", 1)
		o20On := m.opIndex("O20 I38 Switch", 1)
		o21On := m.opIndex("O21 I39 Switch", 1)
		o04Off := m.opIndex("O04 I40 Switch", 0)
		o05Off := m.opIndex("O05 I41 Switch", 0)
		gainOff := m.opIndex("LineOut_Gain_Enable", 0)
		enOn := m.opIndex("LineOut_Enable", 1)
		muteOff := m.opIndex("LineOut_Mute", 0)
		for _, idx := range []int{o48On, o49On, o20On, o21On, o04Off, o05Off, gainOff, enOn, muteOff} {
			if idx < 0 {
				t.Fatalf("missing expected headphone write: ops=%+v", m.ops)
			}
		}
		if max(o48On, o49On, o20On, o21On) >= min(o04Off, o05Off) {
			t.Errorf("jack BE switches must be enabled before speaker BE switches are disabled: ops=%+v", m.ops)
		}
		if enOn >= muteOff {
			t.Errorf("LineOut_Enable=1 must precede LineOut_Mute=0: ops=%+v", m.ops)
		}
	})

	t.Run("OutputBoth_enables_both_BEs_and_unmutes_lineout", func(t *testing.T) {
		m := newBrownieFakeMixer(brownieMainline618Controls())
		if !applyTo(m, browniePaths618[OutputBoth]) {
			t.Fatal("browniePaths618[OutputBoth] failed")
		}
		for _, sw := range []string{
			"O04 I40 Switch", "O05 I41 Switch",
			"O48 I40 Switch", "O49 I41 Switch",
			"O20 I38 Switch", "O21 I39 Switch",
			"LineOut_Enable",
		} {
			if m.written[sw] != 1 {
				t.Errorf("OutputBoth did not enable %q", sw)
			}
		}
		if m.written["LineOut_Gain_Enable"] != 0 || m.written["LineOut_Mute"] != 0 {
			t.Errorf("OutputBoth line-out gain/mute unexpected: %+v", m.written)
		}
		if m.written["Master Playback Volume"] != 110 {
			t.Errorf("OutputBoth Master Playback Volume = %d, want 110", m.written["Master Playback Volume"])
		}
		if m.opIndex("LineOut_Enable", 1) >= m.opIndex("LineOut_Mute", 0) {
			t.Errorf("OutputBoth: LineOut_Enable=1 must precede LineOut_Mute=0: ops=%+v", m.ops)
		}
	})

	t.Run("headphoneOff_mutes_before_disabling_and_skips_absent_on_4_9", func(t *testing.T) {
		m := newBrownieFakeMixer(brownieMainline618Controls())
		if !applyTo(m, headphoneOff) {
			t.Fatal("headphoneOff failed on mainline 6.18 mixer")
		}
		muteOn := m.opIndex("LineOut_Mute", 1)
		enOff := m.opIndex("LineOut_Enable", 0)
		if muteOn < 0 || enOff < 0 || muteOn >= enOff {
			t.Errorf("headphoneOff must write LineOut_Mute=1 before LineOut_Enable=0: ops=%+v", m.ops)
		}

		// 4.9 mixer without LineOut_* controls: headphoneOff is a clean no-op.
		m49 := newBrownieFakeMixer(map[string]int64{
			"O04 I40 Switch": 1,
			"O05 I41 Switch": 1,
		})
		if !applyTo(m49, headphoneOff) {
			t.Fatal("headphoneOff failed on 4.9 mixer lacking LineOut_* controls")
		}
		if len(m49.ops) != 0 {
			t.Errorf("headphoneOff wrote unexpected controls on 4.9 mixer: %+v", m49.ops)
		}
	})
}

func TestTheDot4HeadphoneVolumeCurve(t *testing.T) {
	for name, c := range map[string][VolumeSteps + 1]float64{"6.18": brownieHeadphoneCurve, "4.9": brownieJackCurve} {
		if c == brownieCurve || c[VolumeSteps] != 0 || c[0] > mute {
			t.Errorf("%s: the jack's curve is %v", name, c)
		}
		for i := 1; i < len(c); i++ {
			if c[i] <= c[i-1] {
				t.Errorf("%s: step %d (%v dB) is not over step %d (%v dB)", name, i, c[i], i-1, c[i-1])
			}
		}
	}
	if want := byKernel(brownieHeadphoneCurve, brownieJackCurve); volumeCurves[OutputHeadphone] != want {
		t.Error("the jack does not play by this kernel's curve")
	}
	if g := gainForStep(OutputHeadphone, 0); g != 0 {
		t.Errorf("headphone step 0 gain = %v, want 0", g)
	}
	if g := gainForStep(OutputHeadphone, VolumeSteps); math.Abs(float64(g-1)) > 1e-6 {
		t.Errorf("headphone top step gain = %v, want 1", g)
	}
	if volumeCurves[OutputBoth] != volumeCurves[OutputSpeaker] {
		t.Error("OutputBoth should keep the speaker curve")
	}
}
