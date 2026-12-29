//go:build dot && lidar

package speaker

import (
	"slices"
	"testing"
)

func TestTheEchoPlus2PlaysAt48kHz(t *testing.T) {
	for _, out := range []Output{OutputSpeaker, OutputHeadphone, OutputBoth} {
		if f := formatFor(out); f.rate != 48000 || f.bits != Bits {
			t.Errorf("%s: %d Hz, %d bits; the crossover's filters are made for 48 kHz", out, f.rate, f.bits)
		}
	}
	if PlaybackDevice != 0 || !HasJack || HasBoth {
		t.Errorf("device %d, jack %v, both %v", PlaybackDevice, HasJack, HasBoth)
	}
}

// Step 0 is silence, and from there every step is louder by no more than the one before it was.
func TestTheEchoPlus2VolumeRisesEvenly(t *testing.T) {
	for out, curve := range volumeCurves {
		if g := gainForStep(out, 0); g != 0 {
			t.Errorf("%s: step 0 gain %v, want silence", out, g)
		}
		if g := gainForStep(out, 1); g <= 0 {
			t.Errorf("%s: step 1 is silent", out)
		}
		if g := gainForStep(out, VolumeSteps); g != 1 {
			t.Errorf("%s: top step gain %v, want 1", out, g)
		}
		last := 3.0
		for step := 2; step <= VolumeSteps; step++ {
			rise := curve[step] - curve[step-1]
			if rise < 0.5 || rise > last+1e-9 {
				t.Errorf("%s: step %d rises %.2f dB, after %.2f", out, step, rise, last)
			}
			last = rise
		}
	}
}

// Nothing on the speaker's way is above 0 dB: the codec's volume (127) and the speaker's driver (6) are at
// it, and no gain is offered on top.
func TestTheEchoPlus2NeverPlaysAboveUnity(t *testing.T) {
	limit := map[string]int32{"PCM Playback Volume": 127, "LO Driver Gain Volume": 6}
	check := func(where string, seq []kctl) {
		t.Helper()
		for _, c := range seq {
			if top, ok := limit[c.name]; ok && c.level > top {
				t.Errorf("%s: %s = %d, above %d", where, c.name, c.level, top)
			}
		}
	}
	check("open", openSequence)
	check("init", initSequence)
	for out, seq := range pathSequence {
		check(string(out), withSpeakerGain(seq, out, 40))
		check(string(out), speakerGainControls(40))
	}
	if gainOnPath || OutputBoost != 1 || GainPossible() {
		t.Errorf("gain on top: path %v, boost %v, offered %v", gainOnPath, OutputBoost, GainPossible())
	}
}

// Nothing tells the Echo Plus that a plug is in, so choosing the jack is enough, and Automatic stays on
// the speaker.
func TestTheEchoPlus2TakesTheOwnersWordForTheJack(t *testing.T) {
	if HasJackDetect() || DetectOutput() != OutputSpeaker {
		t.Fatalf("jack detect %v, output %q", HasJackDetect(), DetectOutput())
	}
	for mode, want := range map[OutputMode]Output{
		OutputModeAuto:      OutputSpeaker,
		OutputModeSpeaker:   OutputSpeaker,
		OutputModeHeadphone: OutputHeadphone,
		OutputModeLineIn:    OutputSpeaker,
	} {
		p := &Player{}
		p.outputMode = mode
		if got := p.desiredOutput(DetectOutput()); got != want {
			t.Errorf("mode %v: %s, want %s", mode, got, want)
		}
	}
}

// Opening the stream has the kernel let go of the amplifier. Anything of the codec written for the first time
// after that pops, so the speaker's path has to be whole before it.
func TestTheEchoPlus2SetsItsCodecBeforeTheStreamOpens(t *testing.T) {
	open := map[string]kctl{}
	for _, c := range formatFor(OutputSpeaker).open {
		open[c.name] = c
	}
	for _, c := range slices.Concat(initSequence, pathSequence[OutputSpeaker]) {
		switch c.name {
		case "Output Route": // the kernel starts on the speaker
		case "HP DAC Playback Switch": // the jack's, off as the codec starts
			if c.level != 0 {
				t.Error("the start lets go of the jack's mute with the speaker playing")
			}
		default:
			if got, ok := open[c.name]; !ok || got.level != c.level || got.value != c.value {
				t.Errorf("%s is written after the stream has opened, not before", c.name)
			}
		}
	}
	// The stream is opened again with the jack playing, and nothing may mute it then.
	if _, ok := open["HP DAC Playback Switch"]; ok {
		t.Error("opening the stream writes the jack's mute")
	}
	jack := pathSequence[OutputHeadphone]
	if len(jack) != 2 || jack[0].name != "HP DAC Playback Switch" || jack[0].level != 1 || jack[1].value != "Line Out" {
		t.Errorf("the jack's path is %v, want its mute let go before it is connected", jack)
	}
}

// The codec's input resistors are lists of names, and a number written to one is refused.
func TestTheEchoPlus2LineIn(t *testing.T) {
	for _, r := range []string{"IN1_L to Left Mixer Positive Resistor", "IN1_R to Right Mixer Positive Resistor"} {
		for _, w := range []struct {
			seq  []kctl
			want string
		}{{boardLineIn.up, "10 kOhm"}, {boardLineIn.unroute, "Off"}} {
			i := slices.IndexFunc(w.seq, func(c kctl) bool { return c.name == r })
			if i < 0 || w.seq[i].value != w.want {
				t.Errorf("%s: not set to %q", r, w.want)
			}
		}
	}
	// What the input turns on is turned off again with it.
	for _, c := range boardLineIn.up {
		if c.name == "Output Route" || c.name == "LO DAC Playback Switch" || c.name == "PGA Level Volume" {
			continue // the speaker's own, and a level
		}
		if !slices.ContainsFunc(boardLineIn.unroute, func(u kctl) bool { return u.name == c.name }) {
			t.Errorf("%s stays as it is when the input closes", c.name)
		}
	}
}
