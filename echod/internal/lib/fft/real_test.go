package fft

import (
	"math"
	"math/rand"
	"testing"
)

// The real transform's bins are the complex transform's first n/2+1 of the same signal, and Inverse
// gives the signal back.
func TestRealMatchesComplex(t *testing.T) {
	r := rand.New(rand.NewSource(1))
	for _, n := range []int{4, 8, 64, 2048, 4096} {
		x := make([]float32, n)
		c := make([]complex64, n)
		for i := range x {
			x[i] = float32(r.NormFloat64())
			c[i] = complex(x[i], 0)
		}
		New(n).Forward(c)
		rf := NewReal(n)
		X := make([]complex64, rf.Bins())
		rf.Forward(x, X)
		var errMax, ref float64
		for k := range X {
			d := X[k] - c[k]
			errMax = math.Max(errMax, math.Hypot(float64(real(d)), float64(imag(d))))
			ref = math.Max(ref, math.Hypot(float64(real(c[k])), float64(imag(c[k]))))
		}
		if errMax > 1e-5*ref {
			t.Errorf("n=%d: bins differ from the complex transform by %g (peak %g)", n, errMax, ref)
		}
		y := make([]float32, n)
		keep := append([]complex64(nil), X...)
		rf.Inverse(X, y)
		for k := range X {
			if X[k] != keep[k] {
				t.Fatalf("n=%d: Inverse changed its input", n)
			}
		}
		for i := range x {
			if math.Abs(float64(y[i]-x[i])) > 1e-5 {
				t.Fatalf("n=%d: sample %d came back as %g, was %g", n, i, y[i], x[i])
			}
		}
	}
}

// Differential check of Real.Forward and Real.Inverse against the unspecialized reference loop.
// With exact -j = (0,-1) in the reference tables, output is bit-for-bit identical (including
// Inverse with nonzero DC/Nyquist imaginary parts); against math.Cos(-pi/2) ≈ 6.12e-17 tables,
// max error is bounded by float32 rounding around that 6e-17 twiddle difference.
func TestRealDifferentialAgainstReference(t *testing.T) {
	refButterflies := func(z, tw []complex64) {
		m := len(z)
		for size := 2; size <= m; size <<= 1 {
			half := size / 2
			tb := tw[:half]
			tw = tw[half:]
			for start := 0; start < m; start += size {
				lo := z[start : start+half]
				hi := z[start+half : start+size]
				for j := range lo {
					br, bi := real(hi[j]), imag(hi[j])
					wr, wi := real(tb[j]), imag(tb[j])
					pr, pi := br*wr-bi*wi, br*wi+bi*wr
					ar, ai := real(lo[j]), imag(lo[j])
					lo[j] = complex(ar+pr, ai+pi)
					hi[j] = complex(ar-pr, ai-pi)
				}
			}
		}
	}
	refForward := func(rf *Real, exactNegJ bool, x []float32) []complex64 {
		m := rf.m
		tw := append([]complex64(nil), rf.tw...)
		u := append([]complex64(nil), rf.unfold...)
		if exactNegJ {
			if m >= 4 {
				tw[2] = complex(0, -1) // size=4, j=1
			}
			if m/2 > 0 {
				u[m/2] = complex(0, -1)
			}
		}
		z := make([]complex64, m)
		for i, k := range rf.rev {
			z[i] = complex(x[2*k], x[2*k+1])
		}
		refButterflies(z, tw)
		out := make([]complex64, m+1)
		z0r, z0i := real(z[0]), imag(z[0])
		out[0] = complex(z0r+z0i, 0)
		out[m] = complex(z0r-z0i, 0)
		for k := 1; k < m; k++ {
			ar, ai := real(z[k]), imag(z[k])
			br, bi := real(z[m-k]), -imag(z[m-k])
			er, ei := 0.5*(ar+br), 0.5*(ai+bi)
			or, oi := 0.5*(ai-bi), -0.5*(ar-br)
			wr, wi := real(u[k]), imag(u[k])
			out[k] = complex(er+wr*or-wi*oi, ei+wr*oi+wi*or)
		}
		return out
	}
	refInverse := func(rf *Real, exactNegJ bool, in []complex64) []float32 {
		m := rf.m
		tw := append([]complex64(nil), rf.tw...)
		u := append([]complex64(nil), rf.unfold...)
		if exactNegJ {
			if m >= 4 {
				tw[2] = complex(0, -1)
			}
			if m/2 > 0 {
				u[m/2] = complex(0, -1)
			}
		}
		z := make([]complex64, m)
		for k := 0; k < m; k++ {
			ar, ai := real(in[k]), imag(in[k])
			br, bi := real(in[m-k]), -imag(in[m-k])
			er, ei := 0.5*(ar+br), 0.5*(ai+bi)
			dr, di := 0.5*(ar-br), 0.5*(ai-bi)
			wr, wi := real(u[k]), -imag(u[k])
			or, oi := wr*dr-wi*di, wr*di+wi*dr
			z[rf.rev[k]] = complex(er-oi, -(ei + or))
		}
		refButterflies(z, tw)
		out := make([]float32, 2*m)
		s := 1 / float32(m)
		for k, v := range z {
			out[2*k] = real(v) * s
			out[2*k+1] = -imag(v) * s
		}
		return out
	}

	rng := rand.New(rand.NewSource(42))
	for _, n := range []int{4, 8, 64, 512, 2048} {
		rf := NewReal(n)
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(rng.NormFloat64())
		}
		gotF := make([]complex64, rf.Bins())
		rf.Forward(x, gotF)

		wantExactF := refForward(rf, true, x)
		wantTableF := refForward(rf, false, x)
		var maxDiff float64
		for k := range gotF {
			if gotF[k] != wantExactF[k] {
				// Folded conjugate pair (k, m-k) differs from k vs m-k only when u[m-k] != -conj(u[k]) by 1 ULP.
				d := math.Hypot(float64(real(gotF[k]-wantExactF[k])), float64(imag(gotF[k]-wantExactF[k])))
				if d > 1e-5 {
					t.Fatalf("n=%d Forward[%d]: got %v, wantExact %v (diff %g)", n, k, gotF[k], wantExactF[k], d)
				}
			}
			d := math.Hypot(float64(real(gotF[k]-wantTableF[k])), float64(imag(gotF[k]-wantTableF[k])))
			if d > maxDiff {
				maxDiff = d
			}
		}
		if maxDiff > 1e-5*math.Sqrt(float64(n)) {
			t.Fatalf("n=%d Forward max diff vs table ref = %g", n, maxDiff)
		}

		// Feed arbitrary complex bins including nonzero DC and Nyquist imaginary parts.
		in := make([]complex64, rf.Bins())
		for k := range in {
			in[k] = complex(float32(rng.NormFloat64()), float32(rng.NormFloat64()))
		}
		gotI := make([]float32, n)
		rf.Inverse(in, gotI)
		wantTableI := refInverse(rf, false, in)
		var maxIDiff float64
		for i := range gotI {
			if d := math.Abs(float64(gotI[i] - wantTableI[i])); d > maxIDiff {
				maxIDiff = d
			}
		}
		if maxIDiff > 1e-5 {
			t.Fatalf("n=%d Inverse (with nonzero DC/Nyquist imag) max diff vs ref = %g", n, maxIDiff)
		}
	}
}

func BenchmarkComplex4096(b *testing.B) {
	f := New(4096)
	x := make([]complex64, 4096)
	for i := 0; i < b.N; i++ {
		f.Forward(x)
	}
}

func BenchmarkReal2048(b *testing.B) {
	f := NewReal(2048)
	x := make([]float32, 2048)
	X := make([]complex64, f.Bins())
	for i := 0; i < b.N; i++ {
		f.Forward(x, X)
	}
}

func BenchmarkReal2048Inverse(b *testing.B) {
	f := NewReal(2048)
	x := make([]float32, 2048)
	X := make([]complex64, f.Bins())
	f.Forward(x, X)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.Inverse(X, x)
	}
}
