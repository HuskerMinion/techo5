package array

import (
	"math"
	"math/rand/v2"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fft"
)

// The beam is the same samples a complex transform of each block gives: the real transform it runs on
// (lib/fft Real) is only the cheaper way there.
func TestTheBeamIsWhatAComplexTransformGives(t *testing.T) {
	const rate, n = 16000.0, 256
	g := Geometry{{-0.00064, 0.00961}, {-0.00929, -0.00252}, {0.00064, -0.00961}, {0.00929, 0.00252}}
	bf := NewBeamformer(g, n, rate, 12, -10)
	bf.Beam = 5

	r := rand.New(rand.NewPCG(7, 1))
	const frames = 40 * n
	mics := make([][]float32, len(g))
	for m := range mics {
		mics[m] = make([]float32, frames)
		for i := range mics[m] {
			mics[m][i] = float32(r.Float64()*2 - 1)
		}
	}

	// The same blocks, hop and windows through the complex transform, mirrored and its real part taken.
	f := fft.New(n)
	half := n / 2
	want := make([]float32, frames+n)
	buf := make([]complex64, n)
	x := make([][]complex64, len(g))
	for at := half; at+half <= frames; at += half { // a block ends with each hop of new samples
		for m := range mics {
			for i := range buf {
				var s float32
				if j := at + half - n + i; j >= 0 {
					s = mics[m][j]
				}
				buf[i] = complex(s*bf.win[i], 0)
			}
			f.Forward(buf)
			x[m] = append(x[m][:0], buf[:half+1]...)
		}
		for k := 0; k <= half; k++ {
			var y complex128
			for m := range x {
				y += complex128(bf.w[bf.Beam][k][m]) * complex128(x[m][k])
			}
			buf[k] = complex64(y)
		}
		for k := 1; k < half; k++ {
			buf[n-k] = complex(real(buf[k]), -imag(buf[k]))
		}
		f.Inverse(buf)
		for i := range buf {
			if j := at + half - n + i; j >= 0 {
				want[j] += real(buf[i]) * bf.win[i]
			}
		}
	}

	// Process hands back what the blocks so far have finished: fed a hop at a time, the beam a hop late.
	var got []float32
	for at := 0; at < frames; at += half {
		in := make([][]float32, len(mics))
		for m := range mics {
			in[m] = mics[m][at : at+half]
		}
		got = append(got, bf.Process(in)...)
	}
	var worst, power float64
	for i := n; i < frames-n; i++ {
		d := float64(got[i] - want[i-half])
		worst = math.Max(worst, math.Abs(d))
		power += float64(want[i-half]) * float64(want[i-half])
	}
	if rms := math.Sqrt(power / float64(frames-2*n)); rms < 0.05 {
		t.Fatalf("the reference beam is %.4f rms: nothing to compare", rms)
	}
	if worst > 1e-4 {
		t.Errorf("the beam differs from the complex transform's by up to %.6f", worst)
	}
}

// What a block of four microphones costs: the beam as it runs, the same through the complex transform it
// ran on before, and the locator's four transforms. On an Echo Dot 4th gen (MT8512, 32-bit) a block
// comes every 8 ms.
func BenchmarkBeamBlock(b *testing.B) {
	const rate, n = 16000.0, 256
	g := Geometry{{-0.00064, 0.00961}, {-0.00929, -0.00252}, {0.00064, -0.00961}, {0.00929, 0.00252}}
	r := rand.New(rand.NewPCG(7, 1))
	hop := make([][]float32, len(g))
	for m := range hop {
		hop[m] = make([]float32, n/2)
		for i := range hop[m] {
			hop[m][i] = float32(r.Float64()*2-1) * 1000
		}
	}

	b.Run("real", func(b *testing.B) {
		bf := NewBeamformer(g, n, rate, 12, -10)
		for b.Loop() {
			bf.Process(hop)
		}
	})
	b.Run("complex", func(b *testing.B) {
		bf := NewBeamformer(g, n, rate, 12, -10)
		f := fft.New(n)
		buf := make([]complex64, n)
		x := make([][]complex64, len(g))
		for m := range x {
			x[m] = make([]complex64, n/2+1)
		}
		in := make([]float32, n)
		out := make([]float32, n)
		for b.Loop() {
			for m := range g {
				copy(in[n/2:], hop[m])
				for i := range buf {
					buf[i] = complex(in[i]*bf.win[i], 0)
				}
				f.Forward(buf)
				copy(x[m], buf[:n/2+1])
			}
			w := bf.w[0]
			for k := range n/2 + 1 {
				var y complex64
				for m := range x {
					y += w[k][m] * x[m][k]
				}
				buf[k] = y
			}
			for k := 1; k < n/2; k++ {
				buf[n-k] = complex(real(buf[k]), -imag(buf[k]))
			}
			f.Inverse(buf)
			for i := range out {
				out[i] += real(buf[i]) * bf.win[i]
			}
			copy(out, out[n/2:])
			clear(out[n/2:])
		}
	})
	b.Run("locator", func(b *testing.B) {
		s := NewSpectra(n, rate, 300, 3400)
		block := make([]float32, n)
		copy(block, hop[0])
		copy(block[n/2:], hop[1])
		out := make([]complex64, s.Bins())
		for b.Loop() {
			for range g {
				s.Into(block, out)
			}
		}
	})
}
