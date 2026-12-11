package speaker

import (
	"bytes"
	"encoding/binary"
	"math"
	"os"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

type toneCapPlayback struct{}

func (toneCapPlayback) Write(p []byte) (int, error) { return len(p), nil }
func (toneCapPlayback) Close() error                { return nil }
func (toneCapPlayback) Delay() (int, error)         { return 0, nil }

func withTonePeakCap(t *testing.T, limit float64) {
	t.Helper()
	was := tonePeakCap
	tonePeakCap = func() float64 { return limit }
	t.Cleanup(func() { tonePeakCap = was })
}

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

// On radar, every synthesized system tone is held to radarTonePeak while remaining clearly audible,
// levels already under the cap are left alone, and other boards play uncapped.
func TestRadarTonePeakCapOnSineNotes(t *testing.T) {
	capLimit := int(math.Round(radarTonePeak * math.MaxInt16))
	audibleFloor := int(math.Floor(radarTonePeak * math.MaxInt16 * 0.9))

	withTonePeakCap(t, radarTonePeak)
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
	capLimit := int(math.Round(radarTonePeak * math.MaxInt16))

	for _, c := range []*Clip{ClipWake, ClipTimer, ClipMuteOn, ClipMuteOff} {
		withTonePeakCap(t, 0)
		uncappedHot := tonePeak(tone(c.Note(), 1))
		if uncappedHot <= capLimit {
			t.Fatalf("%s at level 1 peaked at %d, expected above radar cap %d", c.file, uncappedHot, capLimit)
		}

		withTonePeakCap(t, radarTonePeak)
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
	withTonePeakCap(t, radarTonePeak)
	if peak := tonePeak(tone(bar, 0.9)); peak > capLimit || peak < int(math.Floor(radarTonePeak*math.MaxInt16*0.9)) {
		t.Errorf("capped synth note at 0.9 peaked at %d, want near %d", peak, capLimit)
	}

	dir := ownSounds(t)
	hot := &Clip{file: "volume_change"}
	writePeakWAV(t, filepath.Join(dir, "volume_change.wav"), 100, 30000)
	if peak := tonePeak(tone(hot.Note(), toneLevel)); peak > capLimit || peak < int(math.Floor(radarTonePeak*math.MaxInt16*0.9)) {
		t.Errorf("hot owner recording peaked at %d, want near %d", peak, capLimit)
	}

	quiet := &Clip{file: "button_press"}
	writePeakWAV(t, filepath.Join(dir, "button_press.wav"), 100, 1000)
	if peak := tonePeak(tone(quiet.Note(), toneLevel)); peak != 1000 {
		t.Errorf("quiet owner recording peaked at %d, want 1000 unchanged", peak)
	}
}

// At the top steps on the speaker, Chime, Beep, and Bell all respect the radar peak cap, while music (Bed, Play) and speech
// (PlayVoice, PlayVoiceAt) pass through untouched.
func TestRadarTonePeakCapLeavesMusicAndSpeechAlone(t *testing.T) {
	capLimit := int(math.Round(radarTonePeak * math.MaxInt16))
	withTonePeakCap(t, radarTonePeak)
	withTopLimitStep(t, radarTopLimitStep)

	p := &Player{pb: toneCapPlayback{}}
	p.SetResampling(config.ResampleSinc)
	p.outNow.Store(OutputSpeaker)
	p.step.Store(int32(VolumeSteps))

	p.Chime(toneLevel, ToneVolume...)
	if peak := tonePeak(p.Take()); peak == 0 || peak > capLimit {
		t.Errorf("Chime peaked at %d, want within (0, %d]", peak, capLimit)
	}

	p.Beep(880, 80, 0.6)
	if peak := tonePeak(p.Take()); peak == 0 || peak > capLimit {
		t.Errorf("Beep peaked at %d, want within (0, %d]", peak, capLimit)
	}

	p.Bell(VolumeSteps, 0.9, ToneTimer...)
	p.mu.Lock()
	bellPeak := tonePeak(p.bell)
	p.bell = nil
	p.mu.Unlock()
	if bellPeak == 0 || bellPeak > capLimit {
		t.Errorf("Bell peaked at %d, want within (0, %d]", bellPeak, capLimit)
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
	if peak := tonePeak(p.Take()); peak <= capLimit {
		t.Errorf("PlayVoice speech peaked at %d, expected above radar tone cap %d", peak, capLimit)
	}
	p.PlayVoiceAt(speech, Rate)
	if peak := tonePeak(p.Take()); peak <= capLimit {
		t.Errorf("PlayVoiceAt speech peaked at %d, expected above radar tone cap %d", peak, capLimit)
	}
}

// The cap applies only on the internal speaker at the top-limit steps (#951): below step 29, on the
// headphone output or a sink, tones, bells and rings play as loud as they did before the cap; a bell
// or ring going out at step 30 is capped even while the media volume is low.
func TestRadarToneCapOnlyAtTopStepsOnSpeaker(t *testing.T) {
	capLimit := int(math.Round(radarTonePeak * math.MaxInt16))
	withTonePeakCap(t, radarTonePeak)
	withTopLimitStep(t, radarTopLimitStep)

	p := &Player{pb: toneCapPlayback{}}
	p.SetResampling(config.ResampleSinc)
	p.outNow.Store(OutputSpeaker)

	ring := make([]int16, 800)
	for i := range ring {
		ring[i] = int16(0.275 * math.MaxInt16 * math.Sin(2*math.Pi*1300*float64(i)/VoiceRate))
	}
	chime := func() int {
		p.Chime(0.6, ToneTimer...)
		return tonePeak(p.Take())
	}

	p.step.Store(int32(radarTopLimitStep - 1))
	if peak := chime(); peak <= capLimit {
		t.Errorf("a step-28 timer tone peaked at %d: capped below the top steps", peak)
	}
	if got := p.CapRing(ring); tonePeak(got) != tonePeak(ring) {
		t.Errorf("a step-28 ring was changed: peak %d, want %d", tonePeak(got), tonePeak(ring))
	}

	for _, step := range []int{radarTopLimitStep, VolumeSteps} {
		p.step.Store(int32(step))
		if peak := chime(); peak == 0 || peak > capLimit {
			t.Errorf("a step-%d timer tone peaked at %d, want within (0, %d]", step, peak, capLimit)
		}
		if peak := tonePeak(p.CapRing(ring)); peak == 0 || peak > capLimit {
			t.Errorf("a step-%d ring peaked at %d, want within (0, %d]", step, peak, capLimit)
		}
	}

	p.step.Store(5)
	p.Bell(VolumeSteps, 0.9, ToneTimer...)
	p.mu.Lock()
	bellPeak := tonePeak(p.bell)
	p.bell = nil
	p.mu.Unlock()
	if bellPeak == 0 || bellPeak > capLimit {
		t.Errorf("a bell at step 30 with media at 5 peaked at %d, want within (0, %d]", bellPeak, capLimit)
	}

	// An alarm rings at step 30 and stops: a later chime at step 10 plays uncapped.
	p.Ringing(true, VolumeSteps)
	p.step.Store(10)
	if peak := chime(); peak == 0 || peak > capLimit {
		t.Errorf("a chime during a step-30 ring peaked at %d, want within (0, %d]", peak, capLimit)
	}
	p.Ringing(false, VolumeSteps)
	if peak := chime(); peak <= capLimit {
		t.Errorf("a step-10 chime after a step-30 ring ended peaked at %d: still capped", peak)
	}

	p.step.Store(int32(VolumeSteps))
	p.outNow.Store(OutputHeadphone)
	if peak := chime(); peak <= capLimit {
		t.Errorf("a step-30 timer tone on the headphone output peaked at %d: capped off the speaker", peak)
	}
	if got := p.CapRing(ring); tonePeak(got) != tonePeak(ring) {
		t.Errorf("a step-30 ring on the headphone output was changed")
	}
}
