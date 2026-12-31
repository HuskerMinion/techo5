//go:build iris

package led

import "testing"

// Every segment of the ring belongs to one of the five LEDs, and to one only.
func TestIrisLEDsShareOutTheRing(t *testing.T) {
	seen := map[int]int{}
	for _, segs := range irisSegMap {
		for _, s := range segs {
			seen[s]++
		}
	}
	for s := range Segments {
		if seen[s] != 1 {
			t.Errorf("segment %d is on %d LEDs, want 1", s, seen[s])
		}
	}
}

func TestIrisSetFrame(t *testing.T) {
	was := irisLEDWrite
	t.Cleanup(func() { irisLEDWrite = was })
	got := map[byte]byte{}
	irisLEDWrite = func(reg, val byte) error { got[reg] = val; return nil }

	vals := make([]byte, Channels)
	vals[0], vals[3] = 100, 200 // red on the first LED's two segments
	vals[11*3+2] = 50           // blue on one of the last LED's two
	if err := irisSetFrame(vals); err != nil {
		t.Fatal(err)
	}
	for reg, val := range got {
		want := map[byte]byte{0x0d: 150, 0x4f: 25}[reg]
		if val != want {
			t.Errorf("register %#02x is %d, want %d", reg, val, want)
		}
	}
	if len(got) != irisLEDs*3 {
		t.Errorf("%d registers written, want %d", len(got), irisLEDs*3)
	}
}
