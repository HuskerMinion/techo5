package asp

import (
	"math"
	"math/rand"
	"testing"
)

// Bit-exact differential tests comparing cascade64, trimOut, and vendorLimiter.process1 against
// their original scalar reference forms. (crossover and iir cascade are checked in
// TestHoistedIIRAndCrossoverAreBitExact.)
func TestOptimizedDynAndTrimAreBitExact(t *testing.T) {
	rng := rand.New(rand.NewSource(7))

	t.Run("cascade64_and_trimOut", func(t *testing.T) {
		for _, count := range []int{1, 2, 3} {
			makeFilters := func() []*biquad {
				fs := make([]*biquad, count)
				for i := range fs {
					if i%2 == 0 {
						fs[i] = newVendorLowShelf(120+float64(i)*80, 4.0, Rate)
					} else {
						fs[i] = newVendorPeak(300+float64(i)*400, -2.5, 1.2, Rate)
					}
				}
				return fs
			}
			gotF := makeFilters()
			refF := makeFilters()
			gotX := make([]float32, 512)
			refX := make([]float32, 512)
			for i := range gotX {
				v := float32(rng.NormFloat64() * 1.4)
				gotX[i], refX[i] = v, v
			}
			cascade64(gotF, gotX)
			for i, v := range refX {
				y := float64(v)
				for _, f := range refF {
					y = f.step64(y)
				}
				refX[i] = float32(y)
			}
			for i := range gotX {
				if math.Float32bits(gotX[i]) != math.Float32bits(refX[i]) {
					t.Fatalf("cascade64 count=%d sample %d: got %g, want %g", count, i, gotX[i], refX[i])
				}
			}

			(&Chain{trim: 1.3}).trimOut(gotX)
			for i, v := range refX {
				refX[i] = max(-1, min(1, v*1.3))
			}
			for i := range gotX {
				if math.Float32bits(gotX[i]) != math.Float32bits(refX[i]) {
					t.Fatalf("trimOut sample %d: got %g, want %g", i, gotX[i], refX[i])
				}
			}
		}
	})

	// vendorLimiter.process1 with both gIn == 1 and gIn != 1 (+3 dB, like radar band 2),
	// exercising steady-unity, ceiling attack, hold, and full release back to unity.
	t.Run("vendorLimiter_process1", func(t *testing.T) {
		refProcess1 := func(l *vendorLimiter, x []float64) {
			d := l.delay[0]
			n := len(d)
			front, gain, step, held, rel := l.front, l.gain, l.step, l.held, l.rel
			k, ceiling, hold, release := l.gIn, l.ceiling, l.hold, l.release
			for i, in := range x {
				v := in * gain * k
				x[i] = d[front]
				d[front] = v
				if peak := math.Abs(v); peak > ceiling {
					r := ceiling / peak
					gain *= r
					ramp := (1 - r) / float64(n)
					f := r
					for j := front; j >= 0; j-- {
						d[j] *= f
						f += ramp
					}
					for j := n - 1; j > front; j-- {
						d[j] *= f
						f += ramp
					}
					held, rel = 1, 0
					step = (1 - gain) / float64(release)
				} else if held >= 1 {
					if held >= hold {
						held, rel = 0, 1
						gain += step
					} else {
						held++
					}
				} else if rel > 0 {
					gain += step
					if rel >= release {
						rel, gain, step = 0, 1, 0
					} else {
						rel++
					}
				}
				if front++; front == n {
					front = 0
				}
			}
			l.front, l.gain, l.step, l.held, l.rel = front, gain, step, held, rel
		}

		for _, inDB := range []float64{0, 3.0, -2.5} {
			gotL := newVendorLimiter(inDB, -3.0, 180, Rate)
			refL := newVendorLimiter(inDB, -3.0, 180, Rate)
			// 20 blocks of 1024 samples (> 400 ms) so limiter attacks, holds, releases to unity, and attacks again.
			for blk := range 20 {
				gotX := make([]float64, 1024)
				refX := make([]float64, 1024)
				amp := 0.2
				if blk == 1 || blk == 2 || blk == 15 {
					amp = 1.6
				}
				for i := range gotX {
					v := rng.NormFloat64() * amp
					gotX[i], refX[i] = v, v
				}
				gotL.process1(gotX)
				refProcess1(refL, refX)
				for i := range gotX {
					if math.Float64bits(gotX[i]) != math.Float64bits(refX[i]) {
						t.Fatalf("inDB=%g blk=%d sample=%d: got %.17g, want %.17g",
							inDB, blk, i, gotX[i], refX[i])
					}
				}
			}
		}
	})

	// vendorSplit.process3Band and process3Interleaved match each other (and process3) bit-for-bit.
	t.Run("vendorSplit_process3", func(t *testing.T) {
		bandS := newVendorSplit([]float64{90, 350, 2500}, Rate)
		interS := newVendorSplit([]float64{90, 350, 2500}, Rate)
		dispS := newVendorSplit([]float64{90, 350, 2500}, Rate)
		in := make([]float32, 1024)
		bandB := [4][]float64{make([]float64, 1024), make([]float64, 1024), make([]float64, 1024), make([]float64, 1024)}
		interB := [4][]float64{make([]float64, 1024), make([]float64, 1024), make([]float64, 1024), make([]float64, 1024)}
		dispB := [4][]float64{make([]float64, 1024), make([]float64, 1024), make([]float64, 1024), make([]float64, 1024)}
		g := dbToLinear(3.0)
		for blk := range 4 {
			for i := range in {
				in[i] = float32(rng.NormFloat64() * 0.4)
			}
			bandS.process3Band(in, g, bandB[0], bandB[1], bandB[2], bandB[3])
			interS.process3Interleaved(in, g, interB[0], interB[1], interB[2], interB[3])
			dispS.process3(in, g, dispB[0], dispB[1], dispB[2], dispB[3])
			for b := range 4 {
				for i := range in {
					want := math.Float64bits(interB[b][i])
					if math.Float64bits(bandB[b][i]) != want {
						t.Fatalf("band vs interleaved blk=%d band=%d sample=%d: got %.17g, want %.17g",
							blk, b, i, bandB[b][i], interB[b][i])
					}
					if math.Float64bits(dispB[b][i]) != want {
						t.Fatalf("process3 vs interleaved blk=%d band=%d sample=%d: got %.17g, want %.17g",
							blk, b, i, dispB[b][i], interB[b][i])
					}
				}
			}
		}
	})
}
