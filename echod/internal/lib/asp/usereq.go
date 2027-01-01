package asp

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
)

// The listener's own EQ as the vendor's chain has it ("UserEQ": "UserEQ" in the Echo 2nd gen's
// AFE.cfg), the first stage of its Playback path, in front of the FIR. Read out of the vendor's
// library:
//
//   - UserEQ.cfg lists biquads (FilterType, Fc, Q, GaindB) and splits them into the listener's bands
//     in file order: NumBands bands, each owning NumBiquadsPerBand of them (one each when the file does
//     not say), bass, midrange and treble on the units seen.
//   - A band is set to a whole level between LevelRangeMin and LevelRangeMax. Each biquad the band owns
//     is then designed afresh at GaindB = level x BiquadGainScaling (one when the file gives none), at
//     once and keeping the filter's history: no fade, no smoothing. The file's own GaindB is what the
//     filter is before any level is set.
//   - The designs are the parametric EQ's (peq.go): Zölzer's, with the shelves taking no Q. The
//     _CB types (the Echo Dot 5th gen's file) are the RBJ Audio EQ Cookbook's peak and shelves, with
//     the file's Q: checked against the library's own design routine to float32 precision.
//   - A file may carry a headroom curve, a gain the stage takes off by volume when the listener's
//     lift would otherwise clip. How it is applied is not read out yet, so a file with one is refused
//     and the board keeps TECHO5's own tone shelves (tone.go). The Echo 2nd gen's has none.
//
// TECHO5's Bass and Treble map onto the first and last band, in whole dB as levels; a band between
// them stays flat: the Echo 2nd gen's range is the six steps either way that ToneRange already offers.

// userEQ is a UserEQ.cfg, as the stage needs it.
type userEQ struct {
	filters []peqFilter // every biquad the file lists, BYPASS included, in file order
	perBand []int       // how many of them each band owns, in band order
	scaling []float64   // each biquad's gain per level
	lo, hi  int         // the levels a band takes
}

// errHeadroom is a UserEQ.cfg with a headroom curve, which is not read out of the library yet.
var errHeadroom = errors.New("asp: this user EQ has a headroom curve we do not have")

func readUserEQ(path string) (*userEQ, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var f struct {
		Bypass   bool        `json:"Bypass"`
		Biquads  []peqFilter `json:"Biquad Definitions"`
		Bands    int         `json:"NumBands"`
		Lo       int         `json:"LevelRangeMin"`
		Hi       int         `json:"LevelRangeMax"`
		PerBand  []int       `json:"NumBiquadsPerBand"`
		Scaling  []float64   `json:"BiquadGainScaling"`
		Headroom *[]float64  `json:"Headroom Curve"`
	}
	if err := json.Unmarshal(stripComments(raw), &f); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if f.Bypass {
		return nil, nil
	}
	if f.Headroom != nil {
		return nil, fmt.Errorf("%s: %w", path, errHeadroom)
	}
	if f.Bands < 1 || f.Lo > 0 || f.Hi < 0 || f.Lo == f.Hi {
		return nil, fmt.Errorf("%s: %d bands with levels %d to %d", path, f.Bands, f.Lo, f.Hi)
	}
	u := &userEQ{filters: f.Biquads, perBand: f.PerBand, scaling: f.Scaling, lo: f.Lo, hi: f.Hi}
	if u.perBand == nil {
		u.perBand = make([]int, f.Bands)
		for b := range u.perBand {
			u.perBand[b] = 1
		}
	}
	if len(u.perBand) != f.Bands {
		return nil, fmt.Errorf("%s: %d bands but %d counts of biquads", path, f.Bands, len(u.perBand))
	}
	owned := 0
	for _, n := range u.perBand {
		owned += n
	}
	if owned > len(u.filters) {
		return nil, fmt.Errorf("%s: the bands own %d biquads, the file has %d", path, owned, len(u.filters))
	}
	if u.scaling == nil {
		u.scaling = make([]float64, len(u.filters))
		for i := range u.scaling {
			u.scaling[i] = 1
		}
	}
	if len(u.scaling) < owned {
		return nil, fmt.Errorf("%s: %d gain scalings for %d biquads", path, len(u.scaling), owned)
	}
	for i, b := range u.filters[:owned] {
		switch b.FilterType {
		case "BYPASS", "LOW_SHELF", "HIGH_SHELF", "PEAK":
		case "PEAK_CB", "LOW_SHELF_CB", "HIGH_SHELF_CB":
			if b.Q <= 0 {
				return nil, fmt.Errorf("%s: user EQ biquad %d, a %s, has Q %g", path, i+1, b.FilterType, b.Q)
			}
		default:
			return nil, fmt.Errorf("%s: user EQ biquad %d is a %s, which is not one we know the vendor's design of",
				path, i+1, b.FilterType)
		}
		if b.FilterType != "BYPASS" && (b.Fc <= 0 || b.Fc >= Rate/2 || (b.FilterType == "PEAK" && b.Q <= 0)) {
			return nil, fmt.Errorf("%s: user EQ biquad %d, a %s at %g Hz with Q %g, is not a filter", path, i+1,
				b.FilterType, b.Fc, b.Q)
		}
	}
	return u, nil
}

// level is a gain in dB as the whole level the vendor's control takes: rounded, and kept in range.
func (u *userEQ) level(db float64) int {
	return max(u.lo, min(u.hi, int(math.Round(db))))
}

// sections is how many biquads the bands own that are not BYPASS: the stage's sections.
func (u *userEQ) sections() int {
	n := 0
	u.design(make([]int, len(u.perBand)), Rate, func(*biquad, bool) { n++ })
	return n
}

// design designs the stage for one level per band, band order, and hands each section to to: flat
// where it is at no gain, which each of the vendor's designs is the identity at.
func (u *userEQ) design(levels []int, rate int, to func(f *biquad, flat bool)) {
	k := 0
	for b, n := range u.perBand {
		lvl := 0
		if b < len(levels) {
			lvl = levels[b]
		}
		for range n {
			// A file whose scaling is above one would widen the listener's control past its range.
			f, g := u.filters[k], math.Max(-ToneRange, math.Min(ToneRange, float64(lvl)*u.scaling[k]))
			k++
			if f.FilterType == "BYPASS" {
				continue
			}
			to(vendorBiquad(f.FilterType, f.Fc, f.Q, g, rate), g == 0)
		}
	}
}

// vendorBiquad is the vendor's design of one of the user EQ's filter types.
func vendorBiquad(kind string, fc, q, gainDB float64, rate int) *biquad {
	switch kind {
	case "LOW_SHELF":
		return newVendorLowShelf(fc, gainDB, rate)
	case "HIGH_SHELF":
		return newVendorHighShelf(fc, gainDB, rate)
	case "LOW_SHELF_CB", "HIGH_SHELF_CB", "PEAK_CB":
		return newCookbook(kind, fc, q, gainDB, rate)
	default:
		return newVendorPeak(fc, gainDB, q, rate)
	}
}

// newVendorHighShelf is the vendor's high shelf: gainDB above fc, flat below it. Like the low shelf it
// takes no Q, and writes root two as 1.4142, in sqrt(2 V0) too; read out of the vendor's library.
func newVendorHighShelf(fc, gainDB float64, rate int) *biquad {
	k := math.Tan(math.Pi * fc / float64(rate))
	k2 := k * k
	v := math.Pow(10, math.Abs(gainDB)/20)
	sv := math.Sqrt(v) * vendorSqrt2
	if gainDB >= 0 {
		n := 1 / (1 + vendorSqrt2*k + k2)
		return &biquad{
			b0: (v + sv*k + k2) * n,
			b1: 2 * (k2 - v) * n,
			b2: (v - sv*k + k2) * n,
			a1: 2 * (k2 - 1) * n,
			a2: (1 - vendorSqrt2*k + k2) * n,
		}
	}
	n := 1 / (v + sv*k + k2)
	return &biquad{
		b0: (1 + vendorSqrt2*k + k2) * n,
		b1: 2 * (k2 - 1) * n,
		b2: (1 - vendorSqrt2*k + k2) * n,
		a1: 2 * (k2 - v) * n,
		a2: (v - sv*k + k2) * n,
	}
}

// newCookbook is the RBJ Audio EQ Cookbook's peak, low shelf or high shelf, as the vendor's _CB types:
// A = 10^(gain/40), alpha = sin(w0) / 2Q, in double and normalized to a0.
func newCookbook(kind string, fc, q, gainDB float64, rate int) *biquad {
	a := math.Pow(10, gainDB/40)
	w := 2 * math.Pi * fc / float64(rate)
	cw, sw := math.Cos(w), math.Sin(w)
	al := sw / (2 * q)
	ra := 2 * math.Sqrt(a) * al
	var b0, b1, b2, a0, a1, a2 float64
	switch kind {
	case "LOW_SHELF_CB":
		b0 = a * ((a + 1) - (a-1)*cw + ra)
		b1 = 2 * a * ((a - 1) - (a+1)*cw)
		b2 = a * ((a + 1) - (a-1)*cw - ra)
		a0 = (a + 1) + (a-1)*cw + ra
		a1 = -2 * ((a - 1) + (a+1)*cw)
		a2 = (a + 1) + (a-1)*cw - ra
	case "HIGH_SHELF_CB":
		b0 = a * ((a + 1) + (a-1)*cw + ra)
		b1 = -2 * a * ((a - 1) + (a+1)*cw)
		b2 = a * ((a + 1) + (a-1)*cw - ra)
		a0 = (a + 1) - (a-1)*cw + ra
		a1 = 2 * ((a - 1) - (a+1)*cw)
		a2 = (a + 1) - (a-1)*cw - ra
	default: // PEAK_CB
		b0, b1, b2 = 1+al*a, -2*cw, 1-al*a
		a0, a1, a2 = 1+al/a, -2*cw, 1-al/a
	}
	return &biquad{b0: b0 / a0, b1: b1 / a0, b2: b2 / a0, a1: a1 / a0, a2: a2 / a0}
}
