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
