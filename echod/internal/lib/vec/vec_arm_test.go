//go:build arm && !noasm

package vec

import (
	"math"
	"testing"
)

// The canceller's window starts at any sample, so the NEON loops have to take any four-byte alignment,
// write nothing outside what they were given, and agree with the scalar ones. AXPY adds element by
// element, so there it is to the bit.
func TestNEONAtAnyAlignment(t *testing.T) {
	if !hasNEON {
		t.Skip("no NEON")
	}
	for _, n := range []int{16, 17, 31, 32, 48, 1000, 1024} {
		for off := 0; off < 9; off++ {
			a, b := random(n+16, 5), random(n+16, 6)
			var scale float64
			for i := off; i < off+n; i++ {
				scale += math.Abs(float64(a[i]) * float64(b[i+3]))
			}
			got := Dot(a[off:off+n], b[off+3:off+3+n])
			want := dotVFP(&a[off], &b[off+3], n)
			if math.Abs(float64(got-want)) > 1e-6*scale {
				t.Errorf("dot n=%d at %d: %v, want %v", n, off, got, want)
			}
			ref := append([]float32(nil), a...)
			AXPY(a[off:off+n], 0.3, b[off+3:off+3+n])
			axpyVFP(&ref[off], &b[off+3], n, 0.3)
			for i := range a {
				if math.Float32bits(a[i]) != math.Float32bits(ref[i]) {
					t.Fatalf("axpy n=%d at %d, index %d: %v, want %v", n, off, i, a[i], ref[i])
				}
			}
		}
	}
}

func BenchmarkDot1024NEON(b *testing.B) {
	x, y := random(1024, 1), random(1025, 2)[1:]
	for i := 0; i < b.N; i++ {
		sink = dotNEON(&x[0], &y[0], 1024)
	}
}

func BenchmarkDot1024VFP(b *testing.B) {
	x, y := random(1024, 1), random(1025, 2)[1:]
	for i := 0; i < b.N; i++ {
		sink = dotVFP(&x[0], &y[0], 1024)
	}
}

func BenchmarkAXPY1024NEON(b *testing.B) {
	x, y := random(1024, 1), random(1025, 2)[1:]
	for i := 0; i < b.N; i++ {
		axpyNEON(&x[0], &y[0], 1024, 1e-9)
	}
}

func BenchmarkAXPY1024VFP(b *testing.B) {
	x, y := random(1024, 1), random(1025, 2)[1:]
	for i := 0; i < b.N; i++ {
		axpyVFP(&x[0], &y[0], 1024, 1e-9)
	}
}
