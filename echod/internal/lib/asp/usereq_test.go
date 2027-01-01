package asp

import (
	"encoding/json"
	"errors"
	"math"
	"math/cmplx"
	"os"
	"path/filepath"
	"testing"
)

// gainAt is a section's response in dB at hz.
func gainAt(f *biquad, hz float64) float64 {
	z := cmplx.Exp(complex(0, -2*math.Pi*hz/Rate))
	num := complex(f.b0, 0) + complex(f.b1, 0)*z + complex(f.b2, 0)*z*z
	den := 1 + complex(f.a1, 0)*z + complex(f.a2, 0)*z*z
	return 20 * math.Log10(cmplx.Abs(num/den))
}

// The vendor's high shelf mirrors its low shelf: flat at DC, its gain at Nyquist, either way round.
func TestVendorHighShelfEnds(t *testing.T) {
	for _, g := range []float64{-6, -2, 3, 6} {
		s := newVendorHighShelf(5000, g, Rate)
		if d := gainAt(s, 1); math.Abs(d) > 0.01 {
			t.Errorf("%+g dB shelf: %.3f dB at DC", g, d)
		}
		if d := gainAt(s, Rate/2-1); math.Abs(d-g) > 0.05 {
			t.Errorf("%+g dB shelf: %.3f dB at Nyquist", g, d)
		}
	}
	// A cut undoes the boost of the same size: the two are each other's inverse.
	up, down := newVendorHighShelf(5000, 4, Rate), newVendorHighShelf(5000, -4, Rate)
	for _, hz := range []float64{100, 3000, 5000, 9000, 20000} {
		if d := gainAt(up, hz) + gainAt(down, hz); math.Abs(d) > 1e-6 {
			t.Errorf("boost and cut at %g Hz sum to %.6f dB", hz, d)
		}
	}
}

func writeUserEQ(t *testing.T, dir string, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "UserEQ.cfg")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

// userEQFile is a user EQ in the shape the vendor's files have: a low shelf, a peak and a high shelf,
// one per band, a BYPASS to make four, and levels either way.
func userEQFile(extra map[string]any) map[string]any {
	f := map[string]any{
		"Bypass": false,
		"Biquad Definitions": []peqFilter{
			{FilterType: "LOW_SHELF", Fc: 250, Q: 0.7},
			{FilterType: "PEAK", Fc: 1500, Q: 1},
			{FilterType: "HIGH_SHELF", Fc: 5000, Q: 0.7},
			{FilterType: "BYPASS", Fc: 10, Q: 0.7},
		},
		"NumBands": 3, "LevelRangeMin": -5, "LevelRangeMax": 5,
	}
	for k, v := range extra {
		f[k] = v
	}
	return f
}

func TestReadUserEQ(t *testing.T) {
	dir := t.TempDir()
	u, err := readUserEQ(writeUserEQ(t, dir, userEQFile(nil)))
	if err != nil {
		t.Fatal(err)
	}
	if len(u.perBand) != 3 || u.perBand[1] != 1 || u.lo != -5 || u.hi != 5 || u.scaling[2] != 1 {
		t.Errorf("%+v", u)
	}
	// Levels are whole and kept in range.
	for db, want := range map[float64]int{2.4: 2, -2.6: -3, 9: 5, -9: -5} {
		if got := u.level(db); got != want {
			t.Errorf("%g dB is level %d, want %d", db, got, want)
		}
	}

	for what, f := range map[string]map[string]any{
		"a headroom curve":          userEQFile(map[string]any{"Headroom Curve": make([]float64, 31)}),
		"a type it does not design": userEQFile(map[string]any{"Biquad Definitions": []peqFilter{{FilterType: "NOTCH", Fc: 1000, Q: 1}}}),
		"bands owning more biquads": userEQFile(map[string]any{"NumBiquadsPerBand": []int{2, 2, 1}}),
		"no level range":            userEQFile(map[string]any{"LevelRangeMin": 0, "LevelRangeMax": 0}),
	} {
		_, err := readUserEQ(writeUserEQ(t, t.TempDir(), f))
		if err == nil {
			t.Errorf("a user EQ with %s was taken", what)
		}
		if what == "a headroom curve" && !errors.Is(err, errHeadroom) {
			t.Errorf("a headroom curve: %v", err)
		}
	}
}

// filtersFor is the stage's sections at levels that are not flat.
func (u *userEQ) filtersFor(levels []int, rate int) []*biquad {
	var out []*biquad
	u.design(levels, rate, func(f *biquad, flat bool) {
		if !flat {
			out = append(out, f)
		}
	})
	return out
}

// Each band's biquads are designed at the level times their scaling, and a band at level zero is
// flat.
func TestUserEQBandsAndScaling(t *testing.T) {
	u, err := readUserEQ(writeUserEQ(t, t.TempDir(), userEQFile(map[string]any{
		"NumBiquadsPerBand": []int{1, 1, 1}, "BiquadGainScaling": []float64{1, 0.5, 2, 1},
	})))
	if err != nil {
		t.Fatal(err)
	}
	if f := u.filtersFor([]int{0, 0, 0}, Rate); len(f) != 0 {
		t.Errorf("a flat user EQ runs %d filters", len(f))
	}
	f := u.filtersFor([]int{3, 4, -2}, Rate)
	if len(f) != 3 {
		t.Fatalf("%d filters", len(f))
	}
	for i, c := range []struct{ hz, want float64 }{{1, 3}, {1500, 2}, {Rate/2 - 1, -4}} {
		if got := gainAt(f[i], c.hz); math.Abs(got-c.want) > 0.05 {
			t.Errorf("band %d at %g Hz: %.2f dB, want %.2f", i, c.hz, got, c.want)
		}
	}
	// A scaling above one stops at the control's range: -5 at twice is -10, held at -6.
	f = u.filtersFor([]int{0, 0, -5}, Rate)
	if len(f) != 1 {
		t.Fatalf("%d filters", len(f))
	}
	if got := gainAt(f[0], Rate/2-1); math.Abs(got+ToneRange) > 0.05 {
		t.Errorf("treble at -5 scaled twice: %.2f dB, want %.2f", got, -ToneRange)
	}
}

// On a tuning with the vendor's user EQ, Bass and Treble are its outer bands, the middle one stays
// flat, and Clearer speech is TECHO5's own shelf after them. Set directly, the middle band plays too.
func TestTheRadarToneIsTheVendorUserEQ(t *testing.T) {
	dir := radarDir(t)
	writeUserEQ(t, dir, userEQFile(nil))
	tun, err := LoadSet(dir, Radar)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := tun.UserEQ(); !ok || err != nil {
		t.Fatalf("user EQ %v, %v", ok, err)
	}
	c, err := tun.Chain(768)
	if err != nil {
		t.Fatal(err)
	}
	c.SetTone(Tone{Bass: 4, Treble: 9, Speech: SpeechCut})
	if n := len(c.tone.filters); n != 4 {
		t.Fatalf("%d filters, want the three bands and the speech shelf", n)
	}
	if !c.tone.flat[1] {
		t.Errorf("middle band is not flat when unset")
	}
	for _, d := range []struct {
		i        int
		hz, want float64
	}{{0, 1, 4}, {1, 1500, 0}, {2, Rate/2 - 1, 5}} {
		if got := gainAt(c.tone.filters[d.i], d.hz); math.Abs(got-d.want) > 0.05 {
			t.Errorf("filter %d at %g Hz: %.2f dB, want %.2f", d.i, d.hz, got, d.want)
		}
	}
	if got := gainAt(c.tone.filters[3], 1); math.Abs(got-SpeechCut) > 0.05 {
		t.Errorf("the speech shelf is %.2f dB at DC", got)
	}

	c.tone = newUserLevels([]int{4, -3, tun.user.level(9)}, SpeechCut, tun.user, Rate)
	if n := len(c.tone.filters); n != 4 {
		t.Fatalf("%d filters, want the three bands and the speech shelf", n)
	}
	for i, d := range []struct{ hz, want float64 }{{1, 4}, {1500, -3}, {Rate/2 - 1, 5}} {
		if got := gainAt(c.tone.filters[i], d.hz); math.Abs(got-d.want) > 0.05 {
			t.Errorf("filter %d at %g Hz: %.2f dB, want %.2f", i, d.hz, got, d.want)
		}
	}
	if got := gainAt(c.tone.filters[3], 1); math.Abs(got-SpeechCut) > 0.05 {
		t.Errorf("the speech shelf is %.2f dB at DC", got)
	}

	// Without the file the set plays on with TECHO5's own shelves.
	tun, err = LoadSet(radarDir(t), Radar)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := tun.UserEQ(); ok || err == nil {
		t.Errorf("a missing user EQ: %v, %v", ok, err)
	}
}

// The cookbook shelves end at their gain on one side and flat on the other, and the peak reaches its
// gain at its center.
func TestCookbookShelvesAndPeak(t *testing.T) {
	q := 1 / math.Sqrt2
	for _, g := range []float64{-6, 3, 6} {
		lo, hi := newCookbook("LOW_SHELF_CB", 200, q, g, Rate), newCookbook("HIGH_SHELF_CB", 2000, q, g, Rate)
		pk := newCookbook("PEAK_CB", 1000, q, g, Rate)
		for _, c := range []struct {
			name     string
			got, low float64
		}{
			{"low shelf at DC", gainAt(lo, 1), g}, {"low shelf at Nyquist", gainAt(lo, Rate/2-1), 0},
			{"high shelf at DC", gainAt(hi, 1), 0}, {"high shelf at Nyquist", gainAt(hi, Rate/2-1), g},
			{"peak at its center", gainAt(pk, 1000), g}, {"peak at DC", gainAt(pk, 1), 0},
		} {
			if math.Abs(c.got-c.low) > 0.05 {
				t.Errorf("%+g dB %s: %.3f dB", g, c.name, c.got)
			}
		}
	}
}

// The Echo Dot 5th gen's file: a mid band of two opposite cookbook shelves, 200 Hz up and 2 kHz down,
// lifts between them and leaves both ends alone.
func TestACookbookMidBandSitsBetweenItsShelves(t *testing.T) {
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
	fs := u.filtersFor([]int{0, 6, 0}, Rate)
	if len(fs) != 2 {
		t.Fatalf("a mid of 6 designs %d biquads, want its two", len(fs))
	}
	at := func(hz float64) float64 { return gainAt(fs[0], hz) + gainAt(fs[1], hz) }
	if g := at(630); g < 4 {
		t.Errorf("the mid band lifts 630 Hz by %.2f dB", g)
	}
	for _, hz := range []float64{20, 18000} {
		if g := at(hz); math.Abs(g) > 0.3 {
			t.Errorf("the mid band moves %g Hz by %.2f dB", hz, g)
		}
	}
}
