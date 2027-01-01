//go:build !dot

package ambient

import "testing"

func TestLTRCount(t *testing.T) {
	for _, c := range []struct {
		lo, mid, hi uint8
		want        int
	}{{0, 0, 0, 0}, {0x8f, 0, 0, 143}, {0xff, 0xff, 0xff, 1<<20 - 1}, {0x01, 0x02, 0xf3, 0x30201}} {
		if got := ltrCount(c.lo, c.mid, c.hi); got != c.want {
			t.Errorf("ltrCount(%#x, %#x, %#x) = %d, want %d", c.lo, c.mid, c.hi, got, c.want)
		}
	}
}

func TestLTRLux(t *testing.T) {
	for _, c := range []struct {
		n    int
		want float64
	}{{0, 0}, {3, 0}, {6, 2}, {144, 48}} {
		if got := ltrLux(c.n); got != c.want {
			t.Errorf("ltrLux(%d) = %v, want %v", c.n, got, c.want)
		}
	}
}
