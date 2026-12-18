//go:build dot && cannoli && churro

package speaker

import (
	"errors"
	"testing"
)

// Playback opens at 48 kHz, with both DL2 interconnect switches routed on every open and no resampling.
func TestThePopPlaysAt48kHzAndRoutesDL2OnOpen(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone, OutputBoth} {
		f := formatFor(out)
		if f.rate != 48000 || f.bits != Bits {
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
	if PlaybackDevice != 1 || HasJack || HasBoth || DetectOutput() != OutputSpeaker {
		t.Errorf("device %d, jack %v, both %v, output %q", PlaybackDevice, HasJack, HasBoth, DetectOutput())
	}
}

// The amplifier is never taken above 0 dB: the kernel refuses "Master Playback Volume" over 110, and
// nothing here writes more, whatever Speaker gain is asked for.
func TestThePopNeverWritesTheAmplifierAboveUnity(t *testing.T) {
	check := func(where string, seq []kctl) {
		t.Helper()
		for _, c := range seq {
			if c.name == churroMaster && c.level > churroMasterUnity {
				t.Errorf("%s: %s = %d, above %d", where, c.name, c.level, churroMasterUnity)
			}
		}
	}
	check("initSequence", initSequence)
	for out, seq := range pathSequence {
		check(string(out), seq)
		for _, db := range []int{-5, 0, 3, 6, 40} {
			check(string(out), withSpeakerGain(seq, out, db))
			check(string(out), speakerGainControls(db))
		}
	}
	if gainOnPath || mayHaveTAS5805M || GainAvailable() {
		t.Errorf("Speaker gain is offered: path %v, TAS5805M %v", gainOnPath, mayHaveTAS5805M)
	}
	var wrote bool
	for _, c := range initSequence {
		if c.name == churroMaster {
			wrote = c.level == churroMasterUnity
		}
	}
	if !wrote {
		t.Error("initSequence does not put the amplifier at 0 dB (110)")
	}
}

func TestThePopStartsFlatAndFollowsItsCurve(t *testing.T) {
	if DriverTuning {
		t.Error("the driver tuning is on: its files have not been read for this board")
	}
	if g := gainForStep(OutputSpeaker, 0); g != 0 {
		t.Errorf("step 0 gain %v, want silence", g)
	}
	if g := gainForStep(OutputSpeaker, VolumeSteps); g != 1 {
		t.Errorf("top step gain %v, want 1", g)
	}
	if g := gainForStep(OutputSpeaker, 1); g <= 0 {
		t.Errorf("step 1 is silent")
	}
	for step := 2; step <= VolumeSteps; step++ {
		if churroCurve[step] <= churroCurve[step-1] {
			t.Errorf("step %d is no louder than the step below", step)
		}
	}
}

// Home Assistant's Speaker gain is refused: the amplifier's range above 0 dB is gain the kernel refuses,
// and nothing is written for it.
func TestThePopRefusesSpeakerGain(t *testing.T) {
	p := &Player{}
	if err := p.SetSpeakerGain(3); !errors.Is(err, errNoGain) {
		t.Errorf("SetSpeakerGain(3) = %v, want errNoGain", err)
	}
	if GainPossible() || GainAvailable() {
		t.Error("the Pop offers Speaker gain")
	}
	for _, c := range speakerGainControls(6) {
		t.Errorf("a gain write %+v", c)
	}
}
