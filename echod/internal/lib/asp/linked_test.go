package asp

import (
	"math"
	"math/rand"
	"testing"
)

// The same signal on every channel of a Linked chain comes out as a single Chain makes it: sharing the
// dynamics changes nothing where the channels agree.
func TestLinkedAgreesWithAChainOnTheSameSignal(t *testing.T) {
	tun, err := LoadSet(radarDir(t), Radar)
	if err != nil {
		t.Fatal(err)
	}
	const block = 768
	one, err := tun.Chain(block)
	if err != nil {
		t.Fatal(err)
	}
	two, err := tun.Linked(block, 2)
	if err != nil {
		t.Fatal(err)
	}
	one.Volume(0.7)
	two.Volume(0.7)
	r := rand.New(rand.NewSource(4))
	for range 200 {
		x := make([]float32, block)
		for i := range x {
			x[i] = float32(r.NormFloat64() * 0.4)
		}
		l, rr := append([]float32(nil), x...), append([]float32(nil), x...)
		one.Process(x)
		two.Process([][]float32{l, rr})
		for i := range x {
			if math.Abs(float64(x[i]-l[i])) > 1e-6 || l[i] != rr[i] {
				t.Fatalf("sample %d: chain %g, linked %g / %g", i, x[i], l[i], rr[i])
			}
		}
	}
}

// Loud on one side, quiet on the other: the quiet side is brought down with the loud one, where a
// Chain of its own would have left it alone.
func TestLinkedSidesShareTheirGain(t *testing.T) {
	tun, err := LoadSet(radarDir(t), Radar)
	if err != nil {
		t.Fatal(err)
	}
	const block = 768
	two, err := tun.Linked(block, 2)
	if err != nil {
		t.Fatal(err)
	}
	alone, err := tun.Chain(block)
	if err != nil {
		t.Fatal(err)
	}
	var quietLinked, quietAlone float64
	ph := 0.0
	for k := range 600 {
		l, r := make([]float32, block), make([]float32, block)
		for i := range l {
			l[i] = float32(0.95 * math.Sin(ph)) // well over the test compressor's threshold
			r[i] = float32(0.01 * math.Sin(ph))
			ph += 2 * math.Pi * 1000 / Rate
		}
		q := append([]float32(nil), r...)
		two.Process([][]float32{l, r})
		alone.Process(q)
		if k >= 500 {
			quietLinked += float64(peakOf(r))
			quietAlone += float64(peakOf(q))
		}
	}
	if quietLinked >= quietAlone*0.9 {
		t.Errorf("the quiet side came out at %.4f linked and %.4f alone: not brought down with the loud one",
			quietLinked/100, quietAlone/100)
	}
}

// Only the vendor's dynamics are linked.
func TestLinkedNeedsTheVendorsDynamics(t *testing.T) {
	set := Radar
	set.VendorDynamics = false
	tun, err := LoadSet(radarDir(t), set)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tun.Linked(768, 2); err == nil {
		t.Error("a set without the vendor's dynamics was linked")
	}
}
