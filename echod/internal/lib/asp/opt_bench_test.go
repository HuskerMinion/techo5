package asp

import (
	"math"
	"testing"
)

func BenchmarkCascade20(b *testing.B) {
	sec := make([]iirSection, 20)
	for i := range sec {
		f := newButterworth(100+float64(i)*250, Rate, i%2 == 1)
		sec[i] = iirSection{b0: f.b0, b1: f.b1, b2: f.b2, a1: f.a1, a2: f.a2}
	}
	c := newCascade(sec)
	x := make([]float32, 768)
	for i := range x {
		x[i] = float32(0.2 * math.Sin(float64(i)*0.07))
	}
	b.ResetTimer()
	for range b.N {
		c.process(x)
	}
}

func BenchmarkCrossover384(b *testing.B) {
	co := newCrossover([]float64{200, 900, 5000}, Rate)
	x := make([]float32, 384)
	for i := range x {
		x[i] = float32(0.2 * math.Sin(float64(i)*0.07))
	}
	out := [][]float32{make([]float32, 384), make([]float32, 384), make([]float32, 384), make([]float32, 384)}
	b.ResetTimer()
	for range b.N {
		co.process(x, out)
	}
}

// TestHoistedIIRAndCrossoverAreBitExact checks that the hoisted cascade and crossover loops match
// per-sample biquad.step to the bit.
func TestHoistedIIRAndCrossoverAreBitExact(t *testing.T) {
	sec := make([]iirSection, 20)
	for i := range sec {
		if i == 3 || i == 19 {
			sec[i] = flat
			continue
		}
		f := newButterworth(100+float64(i)*250, Rate, i%2 == 1)
		sec[i] = iirSection{b0: f.b0, b1: f.b1, b2: f.b2, a1: f.a1, a2: f.a2}
	}
	fast, slow := newCascade(sec), newCascade(sec)
	x1, x2 := make([]float32, 768), make([]float32, 768)
	for i := range x1 {
		v := float32(0.25*math.Sin(float64(i)*0.05) + 0.12*math.Cos(float64(i)*0.41))
		x1[i], x2[i] = v, v
	}
	fast.process(x1)
	for _, f := range slow {
		for i, v := range x2 {
			x2[i] = f.step(v)
		}
	}
	for i := range x1 {
		if math.Float32bits(x1[i]) != math.Float32bits(x2[i]) {
			t.Fatalf("cascade sample %d: got %g (%08x), want %g (%08x)", i, x1[i], math.Float32bits(x1[i]), x2[i], math.Float32bits(x2[i]))
		}
	}

	coFast := newCrossover([]float64{200, 900, 5000}, Rate)
	coSlow := newCrossover([]float64{200, 900, 5000}, Rate)
	outFast := [][]float32{make([]float32, 384), make([]float32, 384), make([]float32, 384), make([]float32, 384)}
	outSlow := [][]float32{make([]float32, 384), make([]float32, 384), make([]float32, 384), make([]float32, 384)}
	coFast.process(x1[:384], outFast)
	copy(outSlow[3], x1[:384])
	for i, s := range coSlow.splits {
		for j, v := range outSlow[3] {
			outSlow[i][j] = s.low.step(v)
			outSlow[3][j] = s.high.step(v)
		}
	}
	for _, s := range coSlow.splits {
		for k, b := range s.compensated {
			for j, v := range outSlow[b] {
				outSlow[b][j] = s.allpass[k].step(v)
			}
		}
	}
	for b := range 4 {
		for i := range 384 {
			if math.Float32bits(outFast[b][i]) != math.Float32bits(outSlow[b][i]) {
				t.Fatalf("crossover band %d sample %d: got %g, want %g", b, i, outFast[b][i], outSlow[b][i])
			}
		}
	}
}

func BenchmarkVendorSplit1024(b *testing.B) {
	s := newVendorSplit([]float64{90, 350, 2500}, Rate)
	x := make([]float32, 1024)
	for i := range x {
		x[i] = float32(0.2 * math.Sin(float64(i)*0.07))
	}
	bands := make([][][]float64, 4)
	for i := range bands {
		bands[i] = [][]float64{make([]float64, 1024)}
	}
	b.ResetTimer()
	for range b.N {
		s.process(x, 1.0, bands, 0)
	}
}

func BenchmarkVendorMBCL1024(b *testing.B) {
	m := mbcl{
		PreFilterBypass: true, NumBands: 4, Crossovers: []float64{90, 350, 2500},
		Bands: []mbclBand{
			{CompRatio: 4, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 3, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
		},
		Full: mbclLimit{LimThresh: -1, LimRelease: 200},
	}
	s, err := newVendorMBCL(m, Rate, 1024)
	if err != nil {
		b.Fatal(err)
	}
	src := make([]float32, 1024)
	for i := range src {
		src[i] = float32(0.15*math.Sin(float64(i)*0.05) + 0.08*math.Sin(float64(i)*0.31))
	}
	x := make([]float32, 1024)
	b.ResetTimer()
	for range b.N {
		copy(x, src)
		s.process(x)
	}
}

func BenchmarkCascade64Two1024(b *testing.B) {
	fs := []*biquad{
		newVendorLowShelf(150, 5, Rate),
		newVendorPeak(80, 2, 1.0, Rate),
	}
	x := make([]float32, 1024)
	for i := range x {
		x[i] = float32(0.2 * math.Sin(float64(i)*0.07))
	}
	b.ResetTimer()
	for range b.N {
		cascade64(fs, x)
	}
}
