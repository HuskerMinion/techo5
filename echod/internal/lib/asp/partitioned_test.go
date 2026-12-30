package asp

import (
	"math"
	"math/rand"
	"testing"
)

// direct convolves x with h sample by sample, from silence: what any of the FIR paths must give.
func direct(x, h []float32) []float32 {
	y := make([]float32, len(x))
	for n := range x {
		var s float64
		for k := 0; k < len(h) && k <= n; k++ {
			s += float64(h[k]) * float64(x[n-k])
		}
		y[n] = float32(s)
	}
	return y
}

func randTaps(r *rand.Rand, n int) []float32 {
	h := make([]float32, n)
	for i := range h {
		h[i] = float32(r.NormFloat64()*math.Exp(-float64(i)/float64(n/4+1))) * 0.1
	}
	return h
}

// The partitioned path is the exact convolution, for filters shorter than a block, of whole blocks, and
// of a part of one; and switching filters mid-stream gives the new filter's convolution of the whole
// input, as the plain path does.
func TestPartitionedIsTheConvolution(t *testing.T) {
	r := rand.New(rand.NewSource(7))
	for _, c := range []struct{ taps, block int }{
		{2048, 1024}, {1000, 256}, {37, 64}, {2048, 512},
		// not a power of two: uncut, exactly the most that fits uncut, one more, and in three
		{1024, 768}, {1281, 768}, {1282, 768}, {2048, 768}, {512, 960}, {5, 3},
	} {
		h0, h1 := randTaps(r, c.taps), randTaps(r, c.taps)
		f := newFIR([][]float32{h0, h1}, c.block)
		if f.part == nil {
			t.Fatalf("block %d took the plain path", c.block)
		}
		f.use(0)
		x := make([]float32, 6*c.block)
		for i := range x {
			x[i] = float32(r.NormFloat64() * 0.3)
		}
		got := make([]float32, 0, len(x))
		for b := 0; b < len(x); b += c.block {
			if b == 3*c.block {
				f.use(1)
			}
			blk := append([]float32(nil), x[b:b+c.block]...)
			f.process(blk)
			got = append(got, blk...)
		}
		want0, want1 := direct(x, h0), direct(x, h1)
		var worst float64
		for i := range got {
			want := want0[i]
			if i >= 3*c.block {
				want = want1[i]
			}
			worst = math.Max(worst, math.Abs(float64(got[i]-want)))
		}
		if worst > 2e-5 {
			t.Errorf("%d taps on %d-sample blocks: off the convolution by %g", c.taps, c.block, worst)
		}
	}
}

// The partitioned and the plain path agree, fades included, to float32 rounding.
func TestPartitionedMatchesPlain(t *testing.T) {
	for _, c := range []struct{ taps, block int }{{2048, 1024}, {1024, 768}, {2048, 768}} {
		partitionedMatchesPlain(t, c.taps, c.block)
	}
}

func partitionedMatchesPlain(t *testing.T, taps, block int) {
	r := rand.New(rand.NewSource(9))
	hs := [][]float32{randTaps(r, taps), randTaps(r, taps), randTaps(r, taps)}
	fast := newFIR(hs, block)
	plain := newPlainFIR(hs, block)
	for _, f := range []*fir{fast, plain} {
		f.fade(50, 384)
		f.use(2)
	}
	var worst float64
	for b := 0; b < 40; b++ {
		switch b {
		case 5:
			fast.use(0)
			plain.use(0)
		case 9: // a change during that fade
			fast.use(1)
			plain.use(1)
		}
		x := make([]float32, block)
		for i := range x {
			x[i] = float32(r.NormFloat64() * 0.3)
		}
		y := append([]float32(nil), x...)
		fast.process(x)
		plain.process(y)
		for i := range x {
			worst = math.Max(worst, math.Abs(float64(x[i]-y[i])))
		}
	}
	if worst > 2e-5 {
		t.Errorf("partitioned and plain paths differ by %g", worst)
	}
	if fast.fading || plain.fading {
		t.Error("a fade is still running after 40 blocks")
	}
}

func benchFIR(b *testing.B, plainPath, fading bool) {
	r := rand.New(rand.NewSource(3))
	hs := [][]float32{randTaps(r, 2048), randTaps(r, 2048)}
	f := newFIR(hs, 1024)
	if plainPath {
		f = newPlainFIR(hs, 1024)
	}
	f.fade(50, 384)
	f.use(0)
	x := make([]float32, 1024)
	for i := range x {
		x[i] = float32(r.NormFloat64() * 0.3)
	}
	b.SetBytes(1024 * 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if fading && i%40 == 0 {
			f.use(i / 40 % 2)
		}
		f.process(x)
	}
}

// One 1024-sample period of one channel through a 2048-tap filter.
func BenchmarkFIRPlain(b *testing.B)             { benchFIR(b, true, false) }
func BenchmarkFIRPartitioned(b *testing.B)       { benchFIR(b, false, false) }
func BenchmarkFIRPlainFading(b *testing.B)       { benchFIR(b, true, true) }
func BenchmarkFIRPartitionedFading(b *testing.B) { benchFIR(b, false, true) }

// The Echo Show 5's: 768 samples through 1024 taps.
func benchFIR768(b *testing.B, f *fir) {
	r := rand.New(rand.NewSource(3))
	x := make([]float32, 768)
	for i := range x {
		x[i] = float32(r.NormFloat64() * 0.3)
	}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		f.process(x)
	}
}

func BenchmarkFIR768Plain(b *testing.B) {
	benchFIR768(b, newPlainFIR([][]float32{randTaps(rand.New(rand.NewSource(3)), 1024)}, 768))
}

func BenchmarkFIR768Partitioned(b *testing.B) {
	benchFIR768(b, newFIR([][]float32{randTaps(rand.New(rand.NewSource(3)), 1024)}, 768))
}
