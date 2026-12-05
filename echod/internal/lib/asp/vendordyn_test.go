package asp

import (
	"math"
	"math/rand"
	"os"
	"testing"
)

func peakOf(x []float32) float64 {
	var m float64
	for _, v := range x {
		m = math.Max(m, math.Abs(float64(v)))
	}
	return m
}

// The vendor's limiter lets nothing past its ceiling: a peak is caught in full by the gain brought
// down as it arrives and faded into the samples ahead of it.
func TestVendorLimiterHoldsTheCeiling(t *testing.T) {
	l := newVendorLimiter(0, -6, 50, Rate)
	ceil := dbToLinear(-6)
	r := rand.New(rand.NewSource(1))
	x := make([]float32, Rate)
	for i := range x {
		x[i] = float32(r.NormFloat64() * 0.2)
		if r.Intn(500) == 0 {
			x[i] = float32(2 * (r.Float64() - 0.5) * 4) // a peak up to 12 dB over full scale
		}
	}
	l.process(x)
	if p := peakOf(x); p > ceil*(1+1e-6) {
		t.Errorf("peak %.6f over a ceiling of %.6f", p, ceil)
	}
}

// Its release is a straight line back to unity over the release time, which the loader keeps between
// 180 and 400 ms whatever the file asks.
func TestVendorLimiterReleaseIsClamped(t *testing.T) {
	for _, c := range []struct{ ms, wantS float64 }{{20, 0.180}, {250, 0.250}, {900, 0.400}} {
		l := newVendorLimiter(0, -6, c.ms, Rate)
		if want := int(c.wantS * Rate); l.release != want {
			t.Errorf("release %g ms: %d samples, want %d", c.ms, l.release, want)
		}
		// One peak, then silence: the gain is back at exactly one after hold and release.
		x := make([]float32, Rate)
		x[0] = 1
		l.process(x)
		if l.gain != 1 || l.rel != 0 {
			t.Errorf("release %g ms: gain %g after a second", c.ms, l.gain)
		}
	}
}

// Its look-ahead delays the signal by 2 ms and nothing else when there is nothing to catch.
func TestVendorLimiterIsTransparentUnderTheCeiling(t *testing.T) {
	l := newVendorLimiter(0, -1, 180, Rate)
	x := make([]float32, 1000)
	x[0] = 0.5
	l.process(x)
	if d := int(limAheadS * Rate); x[d] != 0.5 || peakOf(x[:d]) != 0 {
		t.Errorf("an impulse did not come out alone %d samples later", d)
	}
}

// A steady tone over the compressor's threshold settles on the hard knee's gain, and no lower than
// gainMin.
func TestVendorCompressorStaticCurve(t *testing.T) {
	for _, c := range []struct{ thresh, ratio, gainMin, levelDB float64 }{
		{-20, 4, -40, -6}, {-30, 10, -12, 0}, {-10, 2, -40, -30},
	} {
		comp := newVendorComp(0, c.thresh, c.ratio, c.gainMin, Rate)
		amp := math.Sqrt2 * dbToLinear(c.levelDB) // a sine at levelDB of power
		x := make([]float32, 48)
		ph := 0.0
		for range 20000 { // 20 s, well past the gain's smoothing
			for i := range x {
				x[i] = float32(amp * math.Sin(ph))
				ph += 2 * math.Pi * 1000 / Rate
			}
			comp.process(x, 48)
		}
		want := 0.0
		if c.levelDB > c.thresh {
			want = math.Max((1-1/c.ratio)*(c.thresh-c.levelDB), c.gainMin)
		}
		if got := 20 * math.Log10(comp.gain); math.Abs(got-want) > 0.05 {
			t.Errorf("%+v: settled at %.2f dB, want %.2f", c, got, want)
		}
	}
}

// In a pause the compressor's level holds rather than decaying to nothing: the main detector only
// moves while the signal stands above the slow background, and once a pause has fallen 38 dB under
// that (under a second) it stops, so the gain does not climb back to unity over a long gap.
func TestVendorCompressorHoldsInPauses(t *testing.T) {
	comp := newVendorComp(0, -30, 10, -40, Rate)
	x := make([]float32, 48)
	ph := 0.0
	for range 10000 {
		for i := range x {
			x[i] = float32(0.7 * math.Sin(ph))
			ph += 2 * math.Pi * 500 / Rate
		}
		comp.process(x, 48)
	}
	clear(x)
	for range 2000 { // 2 s of silence: the gate has closed
		comp.process(x, 48)
	}
	held := comp.lvl[0]
	for range 5000 { // 5 s more
		comp.process(x, 48)
	}
	if comp.lvl[0] != held || held <= comp.threshPow {
		t.Errorf("level moved from %g to %g in silence (threshold %g)", held, comp.lvl[0], comp.threshPow)
	}
	if comp.gain > 0.99 {
		t.Errorf("gain recovered to %.3f over a long pause", comp.gain)
	}
}

// A stream in blocks that are not whole milliseconds goes through the queue: the same output as in
// whole milliseconds, a block less a sample later.
func TestVendorMBCLQueuesOddBlocks(t *testing.T) {
	m := mbcl{
		PreFilterBypass: true, NumBands: 4, Crossovers: []float64{100, 400, 3000},
		Bands: []mbclBand{
			{CompRatio: 4, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 3, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
		},
		Full: mbclLimit{LimThresh: -1, LimRelease: 200},
	}
	r := rand.New(rand.NewSource(2))
	in := make([]float32, 1024*20)
	for i := range in {
		in[i] = float32(r.NormFloat64() * 0.3)
	}
	whole, _ := newVendorMBCL(m, Rate, 384)
	odd, _ := newVendorMBCL(m, Rate, 1024)
	a := append([]float32(nil), in...)
	for p := 0; p+384 <= len(a); p += 384 {
		whole.process(a[p : p+384])
	}
	b := append([]float32(nil), in...)
	for p := 0; p+1024 <= len(b); p += 1024 {
		odd.process(b[p : p+1024])
	}
	lag := Rate/1000 - 1
	n := len(in) / 384 * 384
	for i := lag; i < n; i++ {
		if b[i] != a[i-lag] {
			t.Fatalf("sample %d: %g, want %g", i, b[i], a[i-lag])
		}
	}
}

// The delay the dynamics report is where an impulse first comes out, in whole milliseconds and through
// the queue, and a block allocates nothing once the stream is going.
func TestVendorMBCLDelay(t *testing.T) {
	m := mbcl{
		PreFilterBypass: true, NumBands: 4, Crossovers: []float64{100, 400, 3000},
		Bands: []mbclBand{
			{CompRatio: 4, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 3, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
			{CompRatio: 2, CompThresh: -20, CompGainMin: -20, LimThresh: -3, LimRelease: 200},
		},
		Full: mbclLimit{LimThresh: -1, LimRelease: 200},
	}
	for _, c := range []struct{ block, want int }{{384, compAhead + 96 + 96}, {1024, compAhead + 96 + 96 + 47}} {
		s, err := newVendorMBCL(m, Rate, c.block)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.delay(c.block); got != c.want {
			t.Errorf("block %d: delay %d samples, want %d", c.block, got, c.want)
		}
		x := make([]float32, c.block*3)
		x[0] = 0.1
		for p := 0; p < len(x); p += c.block {
			s.process(x[p : p+c.block])
		}
		first := -1
		for i, v := range x {
			if v != 0 {
				first = i
				break
			}
		}
		if first != c.want {
			t.Errorf("block %d: the impulse comes out at %d, the delay says %d", c.block, first, c.want)
		}
		block := make([]float32, c.block)
		if n := testing.AllocsPerRun(20, func() { s.process(block) }); n != 0 {
			t.Errorf("block %d: %v allocations a block", c.block, n)
		}
		two, _ := newVendorMBCLN(m, Rate, c.block, 2)
		lr := [][]float32{make([]float32, c.block), make([]float32, c.block)}
		two.processN(lr)
		if n := testing.AllocsPerRun(20, func() { two.processN(lr) }); n != 0 {
			t.Errorf("block %d, two channels: %v allocations a block", c.block, n)
		}
	}
}

// benchChain is a radar-shaped tuning of the given dynamics, from a unit's files where
// ECHOLOCAL_VENDOR_DIR names a copy, or skipped.
func benchChain(b *testing.B, vendor bool) *Chain {
	dir := os.Getenv("ECHOLOCAL_VENDOR_DIR")
	if dir == "" {
		b.Skip("set ECHOLOCAL_VENDOR_DIR to a copy of an Echo 2nd gen's /vendor/etc/audio-algorithms")
	}
	set := Radar
	set.VendorDynamics = vendor
	if !vendor {
		set.FadeFrames, set.FadeFrame = 0, 0
	}
	tu, err := LoadSet(dir, set)
	if err != nil {
		b.Fatal(err)
	}
	c, err := tu.Chain(1024)
	if err != nil {
		b.Fatal(err)
	}
	c.Volume(0.6)
	return c
}

func benchProcess(b *testing.B, vendor bool) {
	c := benchChain(b, vendor)
	r := rand.New(rand.NewSource(3))
	x := make([]float32, 1024)
	b.SetBytes(1024 * 4)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for j := range x {
			x[j] = float32(r.NormFloat64() * 0.3)
		}
		c.Process(x)
	}
}

// One 1024-sample period of one channel: what the write loop asks of each chain every 21 ms.
func BenchmarkRadarChainOurs(b *testing.B)   { benchProcess(b, false) }
func BenchmarkRadarChainVendor(b *testing.B) { benchProcess(b, true) }

// The written-out four-band split is the general one, sample for sample.
func TestVendorSplitFourBandsIsTheGeneralOne(t *testing.T) {
	fc := []float64{90, 350, 2500}
	a, b := newVendorSplit(fc, Rate), newVendorSplit(fc, Rate)
	r := rand.New(rand.NewSource(5))
	x := make([]float32, 4096)
	for i := range x {
		x[i] = float32(r.NormFloat64() * 0.3)
	}
	band := func() [][][]float64 {
		out := make([][][]float64, 4)
		for i := range out {
			out[i] = [][]float64{make([]float64, len(x))}
		}
		return out
	}
	fast, general := band(), band()
	a.process(x, 1.3, fast, 0)
	dst := make([][]float64, 4)
	for i := range dst {
		dst[i] = general[i][0]
	}
	b.processAny(x, 1.3, dst)
	for i := range fast {
		for j := range x {
			if fast[i][0][j] != general[i][0][j] {
				t.Fatalf("band %d sample %d: %g, general %g", i, j, fast[i][0][j], general[i][0][j])
			}
		}
	}
}
