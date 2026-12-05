package asp

import (
	"math"
	"math/rand"
	"testing"
)

// lagOf is how many samples late out is against in: the lag that correlates them best.
func lagOf(in, out []float32, most int) int {
	best, bestV := 0, 0.0
	for lag := range most {
		var s float64
		for i := most; i < len(in)-most; i++ {
			s += float64(in[i]) * float64(out[i+lag])
		}
		if math.Abs(s) > bestV {
			best, bestV = lag, math.Abs(s)
		}
	}
	return best
}

// A chain's Delay is how late it lets quiet noise out, within the sample or two its filters smear:
// the Echo Dot 5th gen's at blocks of its frame and not, the Echo 2nd gen's at a block the
// compressor's 1 ms divides and one it does not.
func TestTheChainSaysItsDelay(t *testing.T) {
	quiet := func(n int) []float32 {
		rng := rand.New(rand.NewSource(1))
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(rng.NormFloat64() * 0.003)
		}
		return x
	}
	cannoli, err := LoadSet(cannoliDir(t, []iirSection{flat}, nil), Cannoli)
	if err != nil {
		t.Fatal(err)
	}
	radar, err := LoadSet(radarDir(t), Radar)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name  string
		tun   *Tuning
		block int
	}{
		{"cannoli", cannoli, 768}, {"cannoli", cannoli, 1024}, {"radar", radar, 960}, {"radar", radar, 1024},
	} {
		in := quiet(c.block * 30)
		out := append([]float32(nil), in...)
		var delay int
		if c.name == "cannoli" {
			l, err := c.tun.Linked(c.block, 2)
			if err != nil {
				t.Fatal(err)
			}
			for k := 0; k < len(out); k += c.block {
				l.Process([][]float32{out[k : k+c.block], append([]float32(nil), in[k:k+c.block]...)})
			}
			delay = l.Delay()
		} else {
			ch, err := c.tun.Chain(c.block)
			if err != nil {
				t.Fatal(err)
			}
			for k := 0; k < len(out); k += c.block {
				ch.Process(out[k : k+c.block])
			}
			delay = ch.Delay()
		}
		if got := lagOf(in, out, 1500); got < delay || got > delay+2 {
			t.Errorf("%s at %d: %d samples late, Delay says %d", c.name, c.block, got, delay)
		}
	}
}
