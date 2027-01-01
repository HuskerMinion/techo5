package asp

import (
	"math"
	"math/rand"
	"testing"
)

const plainBlock = 1024

// plainRun feeds in through p a block at a time, in the tone of each block. The path with no tone is
// taken to be the input itself.
func plainRun(p *PlainTone, in []float32, tone func(block int) Tone) []float32 {
	out := append([]float32(nil), in...)
	for b := 0; (b+1)*plainBlock <= len(in); b++ {
		if x := out[b*plainBlock : (b+1)*plainBlock]; p.Active(tone(b)) {
			p.Process(x, in[b*plainBlock:(b+1)*plainBlock], tone(b))
		}
	}
	return out
}

func toneSine(hz, amp float64, blocks int) []float32 {
	x := make([]float32, blocks*plainBlock)
	for i := range x {
		x[i] = float32(amp * math.Sin(2*math.Pi*hz*float64(i)/Rate))
	}
	return x
}

func tonePeak(x []float32) float64 {
	var m float64
	for _, v := range x {
		m = max(m, math.Abs(float64(v)))
	}
	return m
}

// steepest is the largest step from one sample to the next, which is what a click is.
func steepest(x []float32) float64 {
	var m float64
	for i := 1; i < len(x); i++ {
		m = max(m, math.Abs(float64(x[i])-float64(x[i-1])))
	}
	return m
}

// The shelves move what they say they do, and leave the middle alone.
func TestPlainToneMovesBassAndTreble(t *testing.T) {
	for _, c := range []struct {
		tone   Tone
		hz, db float64
	}{
		{Tone{Bass: 6}, 50, 6}, {Tone{Bass: -6}, 50, -6}, {Tone{Bass: 6}, 5000, 0},
		{Tone{Treble: 6}, 14000, 6}, {Tone{Treble: -6}, 14000, -6}, {Tone{Treble: 6}, 200, 0},
		{Tone{Peaks: [MaxTonePeaks]Peak{{FreqHz: 1000, GainDB: 4, Q: 1}}}, 1000, 4},
	} {
		out := plainRun(NewPlainTone(plainBlock, Rate, 0.875), toneSine(c.hz, 0.1, 40), func(int) Tone { return c.tone })
		if got := 20 * math.Log10(tonePeak(out[20*plainBlock:])/0.1); math.Abs(got-c.db) > 0.3 {
			t.Errorf("%+v at %g Hz: %+.2f dB, want %+g", c.tone, c.hz, got, c.db)
		}
	}
}

// Every control at the top, on the loudest sounds there are: nothing passes the ceiling.
func TestPlainToneNeverPassesTheCeiling(t *testing.T) {
	const ceiling = 0.875
	most := Tone{Bass: 6, Treble: 6, Peaks: [MaxTonePeaks]Peak{{FreqHz: 100, GainDB: 6, Q: 0.3}}}
	rng := rand.New(rand.NewSource(1))
	noise, square := make([]float32, 60*plainBlock), make([]float32, 60*plainBlock)
	for i := range noise {
		noise[i] = rng.Float32()*2 - 1
		square[i] = 1
		if i/plainBlock%7 < 3 { // steps right at the start of a block, where nothing sees them coming
			square[i] = -1
		}
	}
	for name, in := range map[string][]float32{"noise": noise, "steps": square,
		"bass": toneSine(60, 1, 60), "middle": toneSine(1000, 1, 60), "treble": toneSine(9000, 1, 60)} {
		out := plainRun(NewPlainTone(plainBlock, Rate, ceiling), in, func(int) Tone { return most })
		// The first block still fades from the sound with no tone, which is the caller's.
		if got := tonePeak(out[plainBlock:]); got > ceiling+1e-6 {
			t.Errorf("%s: peak %v passes %v", name, got, ceiling)
		}
	}
}

// Held under the ceiling, a bass note stays a bass note: the gain comes down, the waveform is not cut off.
func TestPlainToneTurnsDownRatherThanClips(t *testing.T) {
	const hz = 93.75 // a whole number of cycles in eight blocks
	out := plainRun(NewPlainTone(plainBlock, Rate, 0.875), toneSine(hz, 0.8, 120), func(int) Tone { return Tone{Bass: 6} })
	x := out[112*plainBlock:]
	level := func(f float64) float64 {
		var re, im float64
		for i, v := range x {
			w := 2 * math.Pi * f * float64(i) / Rate
			re += float64(v) * math.Cos(w)
			im += float64(v) * math.Sin(w)
		}
		return 2 * math.Hypot(re, im) / float64(len(x))
	}
	var harm float64
	for n := 2.0; n <= 9; n++ {
		harm += level(n*hz) * level(n*hz)
	}
	if thd := math.Sqrt(harm) / level(hz); thd > 0.03 {
		t.Errorf("distortion %.1f%%, want under 3%%", thd*100)
	}
}

// Turning a control while something plays, from flat, back to flat and across, makes no step in the sound
// larger than the louder of the two tones has by itself.
func TestPlainToneChangesWithoutAClick(t *testing.T) {
	up, down := Tone{Bass: 6, Treble: 6}, Tone{Bass: -6, Treble: -6}
	for _, hz := range []float64{60, 440, 3000} {
		in := toneSine(hz, 0.3, 40)
		steady := steepest(plainRun(NewPlainTone(plainBlock, Rate, 0.875), in, func(int) Tone { return up })[20*plainBlock:])
		steady = max(steady, steepest(in))
		for name, c := range map[string][2]Tone{"on": {{}, up}, "off": {up, {}}, "across": {down, up}, "one step": {{Bass: 2}, {Bass: 3}}} {
			out := plainRun(NewPlainTone(plainBlock, Rate, 0.875), in, func(b int) Tone { return c[b/20] })
			if got := steepest(out[15*plainBlock:]); got > steady*1.05+0.3/plainBlock {
				t.Errorf("%g Hz, %s: a step of %.4f, the sound's own are %.4f", hz, name, got, steady)
			}
		}
	}
}

// Back at flat it stands aside for good, and the old tone leaves nothing behind.
func TestPlainToneFlatStandsAside(t *testing.T) {
	p := NewPlainTone(plainBlock, Rate, 0.875)
	if p.Active(Tone{}) {
		t.Error("a new stage is not flat")
	}
	in := toneSine(100, 0.9, 6)
	tones := []Tone{{Bass: 6}, {Bass: 6}, {}, {}, {}, {}}
	out := plainRun(p, in, func(b int) Tone { return tones[b] })
	if p.Active(Tone{}) {
		t.Error("still there after going flat")
	}
	for i := 3 * plainBlock; i < len(in); i++ {
		if out[i] != in[i] {
			t.Fatalf("sample %d is %v, was %v", i, out[i], in[i])
		}
	}
}

func BenchmarkPlainTone(b *testing.B) {
	for name, tone := range map[string]Tone{"bass": {Bass: 6}, "both": {Bass: 6, Treble: 6}} {
		for level, amp := range map[string]float64{"quiet": 0.1, "limiting": 0.9} {
			b.Run(name+"/"+level, func(b *testing.B) {
				p := NewPlainTone(plainBlock, Rate, 0.875)
				in, x := toneSine(100, amp, 1), make([]float32, plainBlock)
				p.Settle(tone)
				b.ReportAllocs()
				for b.Loop() {
					copy(x, in)
					p.Process(x, in, tone)
				}
			})
		}
	}
}
