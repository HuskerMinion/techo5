package speaker

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"
)

type toneCapPlayback struct{}

func (toneCapPlayback) Write(p []byte) (int, error) { return len(p), nil }
func (toneCapPlayback) Close() error                { return nil }
func (toneCapPlayback) Delay() (int, error)         { return 0, nil }

func tonePeak(samples []int16) int {
	most := 0
	for _, s := range samples {
		most = max(most, abs(int(s)))
	}
	return most
}

func writePeakWAV(t *testing.T, path string, ms int, amp int16) {
	t.Helper()
	frames := Rate * ms / 1000
	var b bytes.Buffer
	b.WriteString("RIFF")
	_ = binary.Write(&b, binary.LittleEndian, uint32(36+frames*2))
	b.WriteString("WAVEfmt ")
	_ = binary.Write(&b, binary.LittleEndian, uint32(16))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint16(1))
	_ = binary.Write(&b, binary.LittleEndian, uint32(Rate))
	_ = binary.Write(&b, binary.LittleEndian, uint32(Rate*2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(2))
	_ = binary.Write(&b, binary.LittleEndian, uint16(16))
	b.WriteString("data")
	_ = binary.Write(&b, binary.LittleEndian, uint32(frames*2))
	for range frames {
		_ = binary.Write(&b, binary.LittleEndian, amp)
	}
	if err := os.WriteFile(path, b.Bytes(), 0o644); err != nil {
		t.Fatal(err)
	}
}

// On radar, every synthesized system tone is held to halfTone while remaining clearly audible,
// levels already under the cap are left alone, and other boards play uncapped.
func TestRadarTonePeakCapOnSineNotes(t *testing.T) {
	capLimit := int(math.Round(halfTone * math.MaxInt16))
	audibleFloor := int(math.Floor(halfTone * math.MaxInt16 * 0.9))

	withTonePeakCap(t, halfTone)
	for name, tc := range map[string]struct {
		note  Note
		level float64
	}{
		"volume":   {ToneVolume[0], toneLevel},
		"cancel":   {ToneCancel[0], toneLevel},
		"timer":    {ToneTimer[0], 0.6},
		"alarm":    {AlarmSound("Bells")[0], 0.6},
		"doorbell": {Note{Freq: 784, Ms: 120}, 0.9},
	} {
		peak := tonePeak(tone(tc.note, tc.level))
		if peak > capLimit {
			t.Errorf("%s peaked at %d, past radar cap %d", name, peak, capLimit)
		}
		if peak < audibleFloor {
			t.Errorf("%s peaked at %d, below expected audible level %d", name, peak, audibleFloor)
		}
	}

	preview := tonePeak(tone(ToneVolume[0], previewLevel))
	wantPreview := int(math.Floor(previewLevel * math.MaxInt16))
	if preview < wantPreview-50 || preview > wantPreview+50 {
		t.Errorf("preview tone peaked at %d, want about %d (unchanged under cap)", preview, wantPreview)
	}

	withTonePeakCap(t, 0)
	if peak := tonePeak(tone(ToneVolume[0], toneLevel)); peak <= capLimit {
		t.Errorf("uncapped volume tone peaked at %d, expected above radar cap %d", peak, capLimit)
	}
}

// Stock clips, synthesized clips (doorbell, prompts), and hot owner recordings all pass through the
// same peak cap on radar, while quiet recordings under the cap are not boosted.
func TestRadarTonePeakCapOnClipsAndSynth(t *testing.T) {
	capLimit := int(math.Round(halfTone * math.MaxInt16))

	for _, c := range []*Clip{ClipWake, ClipTimer, ClipMuteOn, ClipMuteOff} {
		withTonePeakCap(t, 0)
		uncappedHot := tonePeak(tone(c.Note(), 1))
		if uncappedHot <= capLimit {
			t.Fatalf("%s at level 1 peaked at %d, expected above radar cap %d", c.file, uncappedHot, capLimit)
		}

		withTonePeakCap(t, halfTone)
		for _, level := range []float64{toneLevel, 0.6, 1} {
			peak := tonePeak(tone(c.Note(), level))
			if peak > capLimit {
				t.Errorf("%s at level %g peaked at %d, past radar cap %d", c.file, level, peak, capLimit)
			}
			if peak == 0 {
				t.Errorf("%s at level %g was silenced by radar cap", c.file, level)
			}
		}
	}

	samples := make([]int16, Rate/5)
	for i := range samples {
		samples[i] = int16(25000 * math.Sin(2*math.Pi*784*float64(i)/Rate))
	}
	bar := Synth(samples)

	withTonePeakCap(t, 0)
	if peak := tonePeak(tone(bar, 0.9)); peak <= capLimit {
		t.Errorf("uncapped synth note at 0.9 peaked at %d, expected above radar cap %d", peak, capLimit)
	}
	withTonePeakCap(t, halfTone)
	if peak := tonePeak(tone(bar, 0.9)); peak > capLimit || peak < int(math.Floor(halfTone*math.MaxInt16*0.9)) {
		t.Errorf("capped synth note at 0.9 peaked at %d, want near %d", peak, capLimit)
	}

	dir := ownSounds(t)
	hot := &Clip{file: "volume_change"}
	writePeakWAV(t, filepath.Join(dir, "volume_change.wav"), 100, 30000)
	if peak := tonePeak(tone(hot.Note(), toneLevel)); peak > capLimit || peak < int(math.Floor(halfTone*math.MaxInt16*0.9)) {
		t.Errorf("hot owner recording peaked at %d, want near %d", peak, capLimit)
	}

	quiet := &Clip{file: "button_press"}
	writePeakWAV(t, filepath.Join(dir, "button_press.wav"), 100, 1000)
	if peak := tonePeak(tone(quiet.Note(), toneLevel)); peak != 1000 {
		t.Errorf("quiet owner recording peaked at %d, want 1000 unchanged", peak)
	}
}

// queuedPeak is the peak of what a call put on the queue, as a share of full scale.
func queuedPeak(p *Player) float64 { return float64(tonePeak(p.Take())) / math.MaxInt16 }

// The Echo 2nd gen's tone ceiling (#951): across steps 0 to 30 on the speaker, with Speaker EQ on (the
// unit's own volume curve in front of the tuning) and off, a tap tone, a timer, an alarm, a clip and
// rings go out no louder than a feedback tone does at step 28, are exactly as they were wherever
// that leaves them under it, hold at the ceiling above it rather than dropping, and so are never
// quieter at a higher step: v1.6.73's halving at steps 29 and 30 left a tap at 29 quieter than at 28.
func TestToneCeilingAcrossSteps(t *testing.T) {
	if panelBuild {
		// The ceiling is the Echo 2nd gen's alone (toneCeilingStep is set only in paths_dot.go), and this
		// test reads a step's level as the queued peak times the step's gain, which the Panel's player has
		// already applied to what it queues.
		t.Skip("the tone ceiling is not used on the Panel, and its queued audio already carries the step's gain")
	}
	quietRing := make([]int16, 800)
	loudRing := make([]int16, 800)
	for i := range quietRing {
		sin := math.Sin(2 * math.Pi * 1300 * float64(i) / VoiceRate)
		quietRing[i] = int16(0.275 * math.MaxInt16 * sin)
		loudRing[i] = int16(0.98 * math.MaxInt16 * sin)
	}
	chime := func(level float64, notes ...Note) func(*Player) float64 {
		return func(p *Player) float64 {
			p.Chime(level, notes...)
			return queuedPeak(p)
		}
	}
	ring := func(pcm []int16) func(*Player) float64 {
		return func(p *Player) float64 { return float64(tonePeak(p.CapRing(pcm))) / math.MaxInt16 }
	}
	sounds := []struct {
		name string
		play func(*Player) float64
	}{
		{"tap", chime(toneLevel, ToneVolume...)},
		{"timer", chime(0.6, ToneTimer[0])},
		{"alarm", chime(0.9, AlarmSound("Bells")[0])},
		{"clip", chime(1, ClipTimer.Note())},
		{"ring", ring(quietRing)},
		{"own ring", ring(loudRing)},
	}

	for _, tuned := range []bool{true, false} {
		p := newTestRadarPlayer(t, tuned)
		ceiling := toneLevel * p.frontGain(radarToneCeilingStep)
		if ceiling <= 0 {
			t.Fatalf("tuned=%v: no level at step %d to hold to", tuned, radarToneCeilingStep)
		}
		for _, snd := range sounds {
			var last, lastGain float64
			held := false
			for step := 0; step <= VolumeSteps; step++ {
				p.SetVolume(step)
				gain := p.frontGain(step)

				withToneCeilingStep(t, 0)
				free := snd.play(p)
				withToneCeilingStep(t, radarToneCeilingStep)
				peak := snd.play(p)
				out := peak * gain

				// One sample's rounding, and the sine's top falling between two samples.
				slack := ceiling*0.005 + 2.0/math.MaxInt16
				switch {
				case out > ceiling+slack:
					t.Errorf("tuned=%v %s step %d: out at %.4f, past the ceiling %.4f", tuned, snd.name, step, out, ceiling)
				case free*gain <= ceiling:
					if peak != free {
						t.Errorf("tuned=%v %s step %d: peak %.4f, want %.4f unchanged under the ceiling", tuned, snd.name, step, peak, free)
					}
				default:
					held = true
					if out < ceiling*0.98-slack {
						t.Errorf("tuned=%v %s step %d: out at %.4f, held below the ceiling %.4f", tuned, snd.name, step, out, ceiling)
					}
				}
				if gain >= lastGain && out < last-slack {
					t.Errorf("tuned=%v %s step %d: out at %.4f, quieter than step %d's %.4f", tuned, snd.name, step, out, step-1, last)
				}
				last, lastGain = out, gain
			}
			if !held && snd.name != "ring" && p.frontGain(VolumeSteps) > p.frontGain(radarToneCeilingStep) {
				t.Errorf("tuned=%v %s: never reached the ceiling", tuned, snd.name)
			}
		}
	}
}

// A tap tone, the case reported in #951: untouched up to step 28, and at steps 29 and 30 it goes out as
// loud as at step 28, neither louder nor (as in v1.6.73) quieter.
func TestToneCeilingHoldsATapAtStep28sLevel(t *testing.T) {
	withToneCeilingStep(t, radarToneCeilingStep)
	p := newTestRadarPlayer(t, true)
	free := float64(tonePeak(toneCapped(ToneVolume[0], toneLevel, 0))) / math.MaxInt16

	out := func(step int) (peak, level float64) {
		p.SetVolume(step)
		p.Chime(toneLevel, ToneVolume...)
		peak = queuedPeak(p)
		return peak, peak * p.frontGain(step)
	}
	for step := 1; step <= radarToneCeilingStep; step++ {
		if peak, _ := out(step); peak != free {
			t.Errorf("step %d: tap peaked at %.4f, want %.4f as before", step, peak, free)
		}
	}
	_, at28 := out(radarToneCeilingStep)
	for _, step := range []int{29, VolumeSteps} {
		peak, level := out(step)
		if peak >= free {
			t.Errorf("step %d: tap peaked at %.4f, not held under %.4f", step, peak, free)
		}
		if math.Abs(level-at28) > at28*0.01 {
			t.Errorf("step %d: tap went out at %.4f, want step 28's %.4f", step, level, at28)
		}
	}
}

// The ceiling is the internal speaker's and the tones' alone: the headphone output and a board with
// no ceiling play uncapped, music and speech pass untouched at step 30, and the step that counts is
// the one the sound goes out at, a bell's own or a ring's while it lasts, not the media's.
func TestToneCeilingOnlyForTonesOnTheSpeaker(t *testing.T) {
	withToneCeilingStep(t, radarToneCeilingStep)
	p := newTestRadarPlayer(t, true)
	top := toneLevel * p.frontGain(radarToneCeilingStep) / p.frontGain(VolumeSteps)
	slack := 2.0 / math.MaxInt16
	timer := func() float64 {
		p.Chime(0.6, ToneTimer[0])
		return queuedPeak(p)
	}
	free := float64(tonePeak(toneCapped(ToneTimer[0], 0.6, 0))) / math.MaxInt16

	p.SetVolume(VolumeSteps)
	if peak := timer(); peak == 0 || peak > top+slack {
		t.Errorf("a step-30 timer tone peaked at %.4f, want within (0, %.4f]", peak, top)
	}

	music := make([]int16, 480*Channels)
	for i := range music {
		music[i] = 20000
	}
	p.Bed().Play(music)
	if peak := tonePeak(p.Bed().Take()); peak != 20000 {
		t.Errorf("Bed music peaked at %d, want 20000 unchanged", peak)
	}
	p.Play(music)
	if peak := tonePeak(p.Take()); peak != 20000 {
		t.Errorf("Play audio peaked at %d, want 20000 unchanged", peak)
	}
	speech := make([]int16, 480)
	for i := range speech {
		speech[i] = int16(20000 * math.Sin(2*math.Pi*400*float64(i)/VoiceRate))
	}
	p.PlayVoice(speech)
	if peak := queuedPeak(p); peak <= top+slack {
		t.Errorf("PlayVoice speech peaked at %.4f, expected above the tones' %.4f", peak, top)
	}

	// A bell at step 30 over media at step 5 is held as step 30's.
	p.SetVolume(5)
	p.Bell(VolumeSteps, 0.9, ToneTimer...)
	p.mu.Lock()
	bell := float64(tonePeak(p.bell)) / math.MaxInt16
	p.bell = nil
	p.mu.Unlock()
	if bell == 0 || bell > top+slack {
		t.Errorf("a bell at step 30 with media at 5 peaked at %.4f, want within (0, %.4f]", bell, top)
	}

	// An alarm rings at step 30 and stops: a chime during it is held as step 30's, one after it is not.
	p.Ringing(true, VolumeSteps)
	p.SetVolume(10)
	if peak := timer(); peak == 0 || peak > top+slack {
		t.Errorf("a chime during a step-30 ring peaked at %.4f, want within (0, %.4f]", peak, top)
	}
	p.Ringing(false, VolumeSteps)
	if peak := timer(); peak != free {
		t.Errorf("a step-10 chime after a step-30 ring ended peaked at %.4f, want %.4f unchanged", peak, free)
	}

	p.SetVolume(VolumeSteps)
	p.outNow.Store(OutputHeadphone)
	if peak := timer(); peak != free {
		t.Errorf("a step-30 timer tone on the headphone output peaked at %.4f, want %.4f unchanged", peak, free)
	}
	p.outNow.Store(OutputSpeaker)
	withToneCeilingStep(t, 0)
	if peak := timer(); peak != free {
		t.Errorf("a step-30 timer tone on a board with no ceiling peaked at %.4f, want %.4f unchanged", peak, free)
	}
}
