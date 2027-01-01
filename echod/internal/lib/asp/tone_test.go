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

// Peaking filters from sound.tone (#927) move only their center frequency, stack after Bass and
// Treble on both shelf and vendor user EQ tunings, narrow with Q, and leave audio bit-for-bit
// unchanged when all gains are zero or no filters are set.
func TestPeakingFiltersShapeOnlyTheirBand(t *testing.T) {
	level := func(s *tone, hz float64) float64 {
		const n = 1 << 14
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(math.Sin(2 * math.Pi * hz * float64(i) / Rate))
		}
		s.process(x)
		var peak float64
		for _, v := range x[n/2:] {
			peak = math.Max(peak, math.Abs(float64(v)))
		}
		return 20 * math.Log10(peak)
	}

	boost := Tone{Peaks: [MaxTonePeaks]Peak{
		{FreqHz: 1000, GainDB: 4.5, Q: 2.0},
		{FreqHz: 250, GainDB: -3.5, Q: 1.5},
	}}
	for _, c := range []struct {
		what       string
		hz         float64
		want, slop float64
	}{
		{"boost at 1 kHz", 1000, 4.5, 0.2},
		{"cut at 250 Hz", 250, -3.5, 0.2},
		{"leaves 60 Hz", 60, 0, 0.3},
		{"leaves 10 kHz", 10000, 0, 0.2},
	} {
		got := level(newTone(boost, Rate), c.hz)
		if math.Abs(got-c.want) > c.slop {
			t.Errorf("%s: %+.2f dB, want %+.2f", c.what, got, c.want)
		}
	}

	// Higher Q narrows the skirt around the same center frequency.
	wide := level(newTone(Tone{Peaks: [MaxTonePeaks]Peak{{FreqHz: 1000, GainDB: 6, Q: 0.5}}}, Rate), 1500)
	narrow := level(newTone(Tone{Peaks: [MaxTonePeaks]Peak{{FreqHz: 1000, GainDB: 6, Q: 6.0}}}, Rate), 1500)
	if !(wide > narrow+1.5) {
		t.Errorf("higher Q did not narrow the skirt: wide=%+.2f dB, narrow=%+.2f dB at 1.5 kHz", wide, narrow)
	}

	// On a vendor user EQ tuning, peaking filters still run after Bass and Treble.
	q := 1 / math.Sqrt2
	u, err := readUserEQ(writeUserEQ(t, t.TempDir(), map[string]any{
		"Bypass": false,
		"Biquad Definitions": []peqFilter{
			{FilterType: "LOW_SHELF_CB", Fc: 200, Q: q},
			{FilterType: "HIGH_SHELF_CB", Fc: 2000, Q: q},
		},
		"NumBands": 2, "NumBiquadsPerBand": []int{1, 1}, "BiquadGainScaling": []float64{1, 1},
		"LevelRangeMin": -6, "LevelRangeMax": 6,
	}))
	if err != nil {
		t.Fatal(err)
	}
	if got := level(newUserTone(boost, u, Rate), 1000); math.Abs(got-4.5) > 0.2 {
		t.Errorf("user EQ tuning with 1 kHz peak: %+.2f dB, want +4.5", got)
	}
}

// With no peaking filters or all gains at 0 dB, output is identical sample for sample — both with
// flat Bass/Treble and alongside non-zero Bass/Treble.
func TestZeroGainPeaksAreSampleIdentical(t *testing.T) {
	in := make([]float32, 1024)
	for i := range in {
		s := float64(i) / Rate
		in[i] = float32(0.4*math.Sin(2*math.Pi*120*s) + 0.3*math.Sin(2*math.Pi*1000*s) + 0.2*math.Sin(2*math.Pi*6000*s))
	}
	zeroPeaks := [MaxTonePeaks]Peak{
		{FreqHz: 100, GainDB: 0, Q: 1},
		{FreqHz: 1000, GainDB: 0, Q: 2},
		{FreqHz: 8000, GainDB: 0, Q: 4},
	}

	// Flat shelves + empty or all-zero peaks: exact identity on the input buffer.
	for _, tc := range []struct {
		name string
		tone Tone
	}{
		{"empty", Tone{}},
		{"all zero gains", Tone{Peaks: zeroPeaks}},
	} {
		if !tc.tone.Flat() {
			t.Errorf("%s: Flat() = false, want true", tc.name)
		}
		got := append([]float32(nil), in...)
		newTone(tc.tone, Rate).process(got)
		for i := range got {
			if got[i] != in[i] {
				t.Fatalf("%s: sample %d changed from %g to %g", tc.name, i, in[i], got[i])
			}
		}
	}

	// Non-zero Bass/Treble + all-zero peaks matches Bass/Treble alone sample for sample.
	base := append([]float32(nil), in...)
	withZero := append([]float32(nil), in...)
	newTone(Tone{Bass: 3, Treble: -2}, Rate).process(base)
	newTone(Tone{Bass: 3, Treble: -2, Peaks: zeroPeaks}, Rate).process(withZero)
	for i := range base {
		if withZero[i] != base[i] {
			t.Fatalf("with zero-gain peaks: sample %d = %g, want %g", i, withZero[i], base[i])
		}
	}
}

// Changing or clearing add-on peaking filters redesigns them in place and keeps their history, so
// clearing or flattening them for an alert does not click.
func TestPeakingFilterChangesKeepHistory(t *testing.T) {
	a := Tone{Peaks: [MaxTonePeaks]Peak{
		{FreqHz: 300, GainDB: 6, Q: 1.2},
		{FreqHz: 2500, GainDB: -5, Q: 2.0},
	}}
	b := Tone{Peaks: [MaxTonePeaks]Peak{
		{FreqHz: 600, GainDB: -4, Q: 1.5},
	}}
	steps := []Tone{a, {}, b, a}
	const block, per = 768, 3
	x := make([]float32, block*per*len(steps))
	for i := range x {
		s := float64(i) / Rate
		x[i] = float32(0.3*math.Sin(2*math.Pi*300*s) + 0.25*math.Sin(2*math.Pi*600*s) + 0.2*math.Sin(2*math.Pi*2500*s))
	}
	got := append([]float32(nil), x...)
	s := newTone(steps[0], Rate)
	restart := append([]float32(nil), x...)
	want := append([]float32(nil), x...)
	ref := [MaxTonePeaks]*biquad{}
	for i := range MaxTonePeaks {
		ref[i] = &biquad{b0: 1}
	}
	for i, st := range steps {
		if i > 0 {
			s.set(st)
		}
		d := newTone(st, Rate)
		for k := range MaxTonePeaks {
			p := st.Peaks[k]
			if p.active() {
				c := newCookbook("PEAK_CB", p.FreqHz, p.Q, p.GainDB, Rate)
				ref[k].b0, ref[k].b1, ref[k].b2, ref[k].a1, ref[k].a2 = c.b0, c.b1, c.b2, c.a1, c.a2
			} else {
				ref[k].b0, ref[k].b1, ref[k].b2 = 1, ref[k].a1, ref[k].a2
			}
		}
		for blk := range per {
			at := (i*per + blk) * block
			s.process(got[at : at+block])
			cascade64(ref[:], want[at:at+block])
			d.process(restart[at : at+block])
		}
	}
	var worst, jump float64
	for i := range got {
		worst = math.Max(worst, math.Abs(float64(got[i]-want[i])))
		jump = math.Max(jump, math.Abs(float64(restart[i]-want[i])))
	}
	if worst > 1e-6 {
		t.Errorf("peaks history: %.2g off a cascade that keeps its history", worst)
	}
	if jump < 1e-2 {
		t.Errorf("peaks restart is only %.2g off, so the test cannot tell", jump)
	}
}
