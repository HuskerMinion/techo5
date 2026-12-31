package interpreter

import (
	"math"
	"math/rand"
	"testing"
)

func refDot(x, w []int32) int32 {
	var sum int32
	for i, v := range x {
		sum += v * w[i]
	}
	return sum
}

func TestDot(t *testing.T) {
	if got := dot(nil, nil); got != 0 {
		t.Fatalf("dot(nil, nil) = %d, want 0", got)
	}
	if got := dot([]int32{}, []int32{1, 2}); got != 0 {
		t.Fatalf("dot(empty) = %d, want 0", got)
	}

	// Edge values that exercise signed 32-bit wraparound.
	edgeX := []int32{math.MaxInt32, math.MinInt32, -1, 1, -255, 255, math.MaxInt32, -2}
	edgeW := []int32{2, -1, math.MinInt32, math.MaxInt32, -128, 127, math.MaxInt32, math.MinInt32}
	for n := 1; n <= len(edgeX); n++ {
		want := refDot(edgeX[:n], edgeW[:n])
		if got := dot(edgeX[:n], edgeW[:n]); got != want {
			t.Fatalf("edge n=%d: dot = %d, want %d", n, got, want)
		}
	}

	// Random vectors covering tail lengths 0..3 and longer runs (w longer than x).
	r := rand.New(rand.NewSource(42))
	for n := 1; n <= 97; n++ {
		x := make([]int32, n)
		w := make([]int32, n+5)
		for i := range x {
			x[i] = int32(r.Intn(511) - 255)
		}
		for i := range w {
			w[i] = int32(r.Intn(256) - 128)
		}
		want := refDot(x, w)
		if got := dot(x, w); got != want {
			t.Fatalf("rand n=%d: dot = %d, want %d", n, got, want)
		}
	}

	// Full-range int32 wraparound across all four accumulators, plus subslices and aliasing.
	for n := 1; n <= 65; n++ {
		x := make([]int32, n+1)
		w := make([]int32, n+1)
		for i := range x {
			x[i] = int32(r.Uint32())
			w[i] = int32(r.Uint32())
		}
		if got, want := dot(x[1:], w[1:]), refDot(x[1:], w[1:]); got != want {
			t.Fatalf("full-range subslice n=%d: dot = %d, want %d", n, got, want)
		}
		if got, want := dot(x, x), refDot(x, x); got != want {
			t.Fatalf("alias n=%d: dot = %d, want %d", n+1, got, want)
		}
	}
}

func TestDotPanicsOnShortWeight(t *testing.T) {
	check := func(name string, x, w []int32) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Fatalf("%s: expected panic", name)
			}
		}()
		dot(x, w)
	}
	backing := make([]int32, 8)
	check("len<x<=cap", make([]int32, 6), backing[:4])
	check("cap<x", make([]int32, 6), make([]int32, 4))
}
