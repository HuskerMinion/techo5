package speaker

import (
	"math"
	"math/cmplx"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// refSigns picks the sign each card channel is summed with in downmixRef, so the echo reference has
// no hole where the room hears the drivers.
//
// A crossover is designed so its drivers add up in the air, and the plain electrical sum of their
// feeds is flat only when they are in phase with each other there. The Echo Studio's vendor voicing
// is not: its mids are in opposite polarity to the woofer and tweeter, so the plain sum of its five
// feeds cancels itself ~12 dB at 200 Hz and ~30 dB at 3 kHz. The microphones still hear every
// driver, by its own path, so the canceller is left to find echo its reference barely carries, in
// the band the wake word lives in. With the mids flipped the sum is flat within ~1 dB, 100 Hz to
// 7 kHz (2027-01-01). The bare design crossover (Linkwitz-Riley) sums flat as it is and keeps +1.
//
// It measures the split's impulse response once, with an impulse small enough that the limiters
// stay out, resets the split, and tries every pattern with the first driver held at +1, keeping the
// one whose sum dips least below the drivers' power sum. All +1 stays unless another pattern is
// at least flipMargin dB better. slots maps card channels to drivers, as spreadDrivers does.
func refSigns(s *asp.Split, slots []int, block int) (signs []int32, plainDip, dip float64) {
	n := s.Drivers()
	signs = make([]int32, len(slots))
	for c := range signs {
		signs[c] = 1
	}
	if n < 2 || n > 8 {
		return signs, 0, 0
	}
	const blocks, amp = 8, 1e-3
	src := [][]float32{make([]float32, block), make([]float32, block)}
	dst := make([][]float32, n)
	for d := range dst {
		dst[d] = make([]float32, block)
	}
	ir := make([][]float64, n)
	for b := range blocks {
		clear(src[0])
		clear(src[1])
		if b == 0 {
			src[0][0], src[1][0] = amp, amp
		}
		if err := s.Process(src, dst); err != nil {
			s.Reset()
			return signs, 0, 0
		}
		for d := range dst {
			for _, v := range dst[d] {
				ir[d] = append(ir[d], float64(v)/amp)
			}
		}
	}
	s.Reset()

	// The drivers' responses on a log grid over the band the canceller has to work in.
	const points, lo, hi = 120, 100.0, 7000.0
	h := make([][]complex128, n)
	pow := make([]float64, points)
	for d := range h {
		h[d] = make([]complex128, points)
	}
	for k := range points {
		f := lo * math.Pow(hi/lo, float64(k)/(points-1))
		step := cmplx.Rect(1, -2*math.Pi*f/Rate)
		for d := range n {
			var acc complex128
			ph := complex(1, 0)
			for _, v := range ir[d] {
				acc += complex(v, 0) * ph
				ph *= step
			}
			h[d][k] = acc
			pow[k] += real(acc)*real(acc) + imag(acc)*imag(acc)
		}
	}
	var most float64
	for _, p := range pow {
		most = math.Max(most, p)
	}
	worst := func(g []float64) float64 {
		w := math.Inf(1)
		for k := range points {
			if pow[k] < most*1e-4 { // 40 dB under the loudest: nothing there to cancel
				continue
			}
			var sum complex128
			for d := range n {
				sum += complex(g[d], 0) * h[d][k]
			}
			w = math.Min(w, 10*math.Log10((real(sum)*real(sum)+imag(sum)*imag(sum)+1e-30)/pow[k]))
		}
		return w
	}
	const flipMargin = 1.0
	g := make([]float64, n)
	best := make([]float64, n)
	for d := range best {
		best[d] = 1
	}
	plainDip = worst(best)
	dip = plainDip
	for m := 0; m < 1<<(n-1); m++ {
		g[0] = 1
		for d := 1; d < n; d++ {
			g[d] = 1
			if m&(1<<(d-1)) != 0 {
				g[d] = -1
			}
		}
		if w := worst(g); w > dip+flipMargin || (w > dip && !allPlus(best)) {
			dip = w
			copy(best, g)
		}
	}
	for c, d := range slots {
		if d >= 0 && d < n && best[d] < 0 {
			signs[c] = -1
		}
	}
	return signs, plainDip, dip
}

func allPlus(g []float64) bool {
	for _, v := range g {
		if v < 0 {
			return false
		}
	}
	return true
}
