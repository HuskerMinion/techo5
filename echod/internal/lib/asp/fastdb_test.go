package asp

import (
	"math"
	"math/rand"
	"testing"
)

func TestFastDBAgreesWithMath(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	for i := 0; i < 1000000; i++ {
		v := math.Exp(rng.Float64()*60 - 50)
		if i < 2000 {
			v = 1 + float64(i-1000)*1e-6
		}
		if got, want := levelDB(v), 20*math.Log10(v); math.Abs(got-want) > 1e-12 {
			t.Fatalf("levelDB(%g) = %.17g, want %.17g", v, got, want)
		}
		db := rng.Float64()*200 - 160
		if i%3 == 0 {
			db *= math.Exp(-rng.Float64() * 40)
		}
		if got, want := gainOf(db), math.Pow(10, db/20); math.Abs(got-want) > 1e-13*want {
			t.Fatalf("gainOf(%g) = %.17g, want %.17g", db, got, want)
		}
	}
}

// What the band's compressor and the limiter were before they were made faster.
func oldBand(b *bandState, x []float32) {
	for i := range x {
		x[i] *= b.compGain
	}
	for i, v := range x {
		a, level := math.Abs(float64(v)), -120.0
		if a > b.env {
			b.env = a
		} else {
			b.env += (a - b.env) * b.relCo
		}
		if b.env > 0 {
			level = 20 * math.Log10(b.env)
		}
		want := 0.0
		if level > b.compThreshDB {
			want = math.Max(-(level-b.compThreshDB)*(1-1/b.compRatio), b.compGainMinDB)
		}
		b.gainDB = approach(b.gainDB, want, b.attack, b.relCo)
		x[i] = float32(float64(v) * math.Pow(10, b.gainDB/20))
	}
	for i := range x {
		x[i] *= b.limGain
	}
	oldLimiter(b.lim, x)
}

func oldLimiter(l *limiter, x []float32) {
	n := len(l.delay)
	for i, v := range x {
		want := 1.0
		if a := math.Abs(float64(v)); a > l.ceiling {
			want = l.ceiling / a
		}
		l.want[l.front] = want
		for l.head != l.tail {
			back := (l.tail - 1 + len(l.low)) % len(l.low)
			if l.want[l.low[back]] < want {
				break
			}
			l.tail = back
		}
		l.low[l.tail] = l.front
		l.tail = (l.tail + 1) % len(l.low)
		out := l.delay[l.front]
		l.delay[l.front] = v
		l.front = (l.front + 1) % n
		if l.low[l.head] == l.front {
			l.head = (l.head + 1) % len(l.low)
		}
		target := l.want[l.low[l.head]]
		switch {
		case target < l.gain:
			l.gain += (target - l.gain) * l.attack
			l.held = l.hold
		case l.held > 0:
			l.held--
		default:
			l.gain += (target - l.gain) * l.relCo
		}
		x[i] = float32(math.Max(-l.ceiling, math.Min(l.ceiling, float64(out)*l.gain)))
	}
}

func testBand(hold int) *bandState {
	b := &bandState{
		compThreshDB: -24, compRatio: 3, compGainMinDB: -18, compGain: 1.4, limGain: 1.7,
		attack: smoothing(attack, Rate), relCo: smoothing(millis(120), Rate),
		lim: newLimiter(-6, millis(80), Rate),
	}
	b.lim.hold = hold
	return b
}

// Loud and quiet passages, silence and clicks, as a film has them.
func passage(rng *rand.Rand, x []float32, block int) {
	amp := []float64{0.5, 0.01, 0, 1.5, 0.08, 1e-6}[block/40%6]
	for i := range x {
		n := float64(block*len(x) + i)
		x[i] = float32(amp * (0.6*math.Sin(n/37) + 0.3*rng.NormFloat64()))
		if rng.Intn(5000) == 0 {
			x[i] = 2
		}
	}
}

// The limiter must be the same to the bit, and the compressor to the last bit of a float32 sample.
func TestFasterCompressorSoundsTheSame(t *testing.T) {
	for _, hold := range []int{0, 100} {
		rng := rand.New(rand.NewSource(11))
		got, ref := testBand(hold), testBand(hold)
		gl, rl := testBand(hold).lim, testBand(hold).lim
		off, total := 0, 0
		x := make([]float32, 512)
		for block := 0; block < 3000; block++ {
			passage(rng, x, block)
			a, b := append([]float32(nil), x...), append([]float32(nil), x...)
			gl.process(a)
			oldLimiter(rl, b)
			for i := range a {
				if math.Float32bits(a[i]) != math.Float32bits(b[i]) {
					t.Fatalf("limiter, block %d sample %d: got %g, want %g", block, i, a[i], b[i])
				}
			}
			copy(a, x)
			copy(b, x)
			got.process(a)
			oldBand(ref, b)
			for i := range a {
				d := int64(math.Float32bits(a[i])) - int64(math.Float32bits(b[i]))
				if d < -1 || d > 1 {
					t.Fatalf("compressor, block %d sample %d: got %g, want %g", block, i, a[i], b[i])
				}
				if total++; d != 0 {
					off++
				}
			}
		}
		t.Logf("hold %d: %d of %d samples differ, by the last bit", hold, off, total)
	}
}

func benchmarkBand(b *testing.B, f func(*bandState, []float32)) {
	rng := rand.New(rand.NewSource(5))
	in, x := make([]float32, 480), make([]float32, 480)
	passage(rng, in, 0)
	s := testBand(0)
	for i := 0; i < b.N; i++ {
		copy(x, in)
		f(s, x)
	}
}

func BenchmarkBand480(b *testing.B)    { benchmarkBand(b, (*bandState).process) }
func BenchmarkBandOld480(b *testing.B) { benchmarkBand(b, oldBand) }
