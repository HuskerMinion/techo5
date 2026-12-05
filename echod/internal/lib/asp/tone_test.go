package asp

import (
	"math"
	"testing"
)

// A tone control that does nothing where it says it does nothing matters as much as the part that
// does something: the shelves sit in front of a compressor that was set up against the mids, and a
// bass control that moved them would move what the whole tuning is anchored to.
func TestShelvesMoveOnlyTheirOwnEnd(t *testing.T) {
	level := func(s *tone, hz float64) float64 {
		const n = 1 << 14
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(math.Sin(2 * math.Pi * hz * float64(i) / Rate))
		}
		s.process(x)
		// The tail only: the filter's own start is not what it settles at.
		var peak float64
		for _, v := range x[n/2:] {
			peak = math.Max(peak, math.Abs(float64(v)))
		}
		return 20 * math.Log10(peak)
	}

	for _, c := range []struct {
		what       string
		tone       Tone
		hz         float64
		want, slop float64
	}{
		{"bass down at 60 Hz", Tone{Bass: -4}, 60, -4, 0.7},
		{"bass down leaves 1 kHz", Tone{Bass: -4}, 1000, 0, 0.5},
		{"bass up at 60 Hz", Tone{Bass: 5}, 60, 5, 0.7},
		{"treble down at 12 kHz", Tone{Treble: -4}, 12000, -4, 0.7},
		{"treble down leaves 500 Hz", Tone{Treble: -4}, 500, 0, 0.5},
		{"flat leaves 60 Hz", Tone{}, 60, 0, 0.01},
		{"flat leaves 12 kHz", Tone{}, 12000, 0, 0.01},
		{"clearer speech down at 120 Hz", Tone{Speech: SpeechCut}, 120, SpeechCut, 1},
		{"clearer speech leaves 2 kHz", Tone{Speech: SpeechCut}, 2000, 0, 0.7},
	} {
		got := level(newTone(c.tone, Rate), c.hz)
		if math.Abs(got-c.want) > c.slop {
			t.Errorf("%s: %+.2f dB, expected %+.0f", c.what, got, c.want)
		}
	}
}

// Nothing a configuration can say may take the driver somewhere the tuning was not designed for.
func TestToneIsBounded(t *testing.T) {
	got := Tone{Bass: 40, Treble: -40}.clamped()
	if got.Bass != ToneRange || got.Treble != -ToneRange {
		t.Errorf("a tone of 40 and -40 clamped to %+v, expected ±%v", got, ToneRange)
	}
}

// Clearer speech only ever cuts, and no deeper than SpeechCut.
func TestSpeechShelfIsBounded(t *testing.T) {
	if got := (Tone{Speech: -40}).clamped().Speech; got != SpeechCut {
		t.Errorf("a speech shelf of -40 clamped to %v, expected %v", got, SpeechCut)
	}
	if got := (Tone{Speech: 5}).clamped().Speech; got != 0 {
		t.Errorf("a speech shelf of +5 clamped to %v, expected 0", got)
	}
}

// A change of tone redesigns the sections in place and keeps their history: what comes out is what
// one cascade whose coefficients change at that sample makes, with no restart from silence. The same
// for words flattening the listener's control under Clearer speech's shelf, and for coming back.
func TestAToneChangeKeepsTheFiltersHistory(t *testing.T) {
	q := 1 / math.Sqrt2
	u, err := readUserEQ(writeUserEQ(t, t.TempDir(), map[string]any{
		"Bypass": false,
		"Biquad Definitions": []peqFilter{
			{FilterType: "LOW_SHELF_CB", Fc: 200, Q: q},
			{FilterType: "HIGH_SHELF_CB", Fc: 200, Q: q},
			{FilterType: "HIGH_SHELF_CB", Fc: 2000, Q: q},
			{FilterType: "HIGH_SHELF_CB", Fc: 2000, Q: q},
		},
		"NumBands": 3, "NumBiquadsPerBand": []int{1, 2, 1}, "BiquadGainScaling": []float64{1, 1, -1, 1},
		"LevelRangeMin": -6, "LevelRangeMax": 6,
	}))
	if err != nil {
		t.Fatal(err)
	}
	music := Tone{Bass: 6, Treble: 5}
	words := Tone{Speech: SpeechCut}
	steps := []Tone{music, words, music, {}, music}
	const block, per = 768, 3
	x := make([]float32, block*per*len(steps))
	for i := range x {
		s := float64(i) / Rate
		x[i] = float32(0.3*math.Sin(2*math.Pi*80*s) + 0.2*math.Sin(2*math.Pi*440*s) + 0.1*math.Sin(2*math.Pi*3000*s))
	}
	for _, c := range []struct {
		name string
		make func(Tone) *tone
	}{
		{"shelves", func(t Tone) *tone { return newTone(t, Rate) }},
		{"user EQ", func(t Tone) *tone { return newUserTone(t, u, Rate) }},
	} {
		got := append([]float32(nil), x...)
		s := c.make(steps[0])
		// The reference runs every section at every sample, each coefficient change at its sample.
		want := append([]float32(nil), x...)
		var ref []*biquad
		restart := append([]float32(nil), x...)
		for i, st := range steps {
			if i > 0 {
				s.set(st)
			}
			d := c.make(st)
			for k, f := range d.filters {
				if k == len(ref) {
					ref = append(ref, &biquad{})
				}
				ref[k].b0, ref[k].b1, ref[k].b2, ref[k].a1, ref[k].a2 = f.b0, f.b1, f.b2, f.a1, f.a2
			}
			for b := range per {
				at := (i*per + b) * block
				s.process(got[at : at+block])
				cascade64(ref, want[at:at+block])
				d.process(restart[at : at+block])
			}
		}
		var worst, jump float64
		for i := range got {
			worst = math.Max(worst, math.Abs(float64(got[i]-want[i])))
			jump = math.Max(jump, math.Abs(float64(restart[i]-want[i])))
		}
		if worst > 1e-6 {
			t.Errorf("%s: %.2g off a cascade that keeps its history", c.name, worst)
		}
		// Filters made afresh at each change would have been this far off it.
		if jump < 1e-2 {
			t.Errorf("%s: a restart is only %.2g off, so the test cannot tell", c.name, jump)
		}
	}
}
