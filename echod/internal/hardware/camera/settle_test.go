//go:build !dot && !spot && !panel

package camera

import "testing"

// The two settle settings, as the registers hold them: the usual one is what every Show had, and the long
// one is what dabo53ck wrote on a Show 8 (#1303).
func TestSettle(t *testing.T) {
	was := longSettle.Load()
	t.Cleanup(func() { longSettle.Store(was) })
	s := &mmio{mem: make([]byte, 0x400)}
	const lanes = 1<<26 | 1<<16 | 1<<4 | 1
	is := func(what string, ctl, tim uint32) {
		t.Helper()
		if c, l := s.rd(regNcsi2Ctl), s.rd(regNcsi2LnrdTim); c != ctl || l != tim {
			t.Errorf("%s: %#x %#x, want %#x %#x", what, c, l, ctl, tim)
		}
	}
	setSettle(s, false)
	s.mask(regNcsi2Ctl, 0, lanes)
	is("the usual one", lanes|1<<7, 0x1E00)

	longSettle.Store(false)
	s.wr(regSeninf1Mux, 0x9EFF8080)
	if !trySettle(s) || !longSettle.Load() {
		t.Error("the long one was not tried, or not kept for the next start")
	}
	is("the long one", lanes, 0x3C00)
	if m := s.rd(regSeninf1Mux); m != 0x9EFF8080 {
		t.Errorf("the mux was left at %#x", m)
	}
	if trySettle(s) {
		t.Error("not back to the usual one")
	}
	is("back", lanes|1<<7, 0x1E00)
}
