package fonts

import "golang.org/x/image/math/fixed"

// A string's width in a Stack depends only on the string and the Stack's layers, and a page measures
// the same strings every frame: the Spot's settings screen lays out every row of its list again for
// each frame of a drag (wrapping, row heights, the list's length), and measuring them was two fifths
// of a frame, a glyph advance and a kerning pair at a time, each looking up the layer that draws the
// character (/run/techo5/profile, BenchmarkSpotSheetScroll). A Stack keeps the widths it measured
// lately; widthKeepMost bounds how many, past which they all go, as glyphKeep's masks do.
const widthKeepMost = 4096

// widthKeep is the widths a Stack measured lately, under its lock. gen counts the times its layers
// changed (a broken one dropped, guard): a width measured across such a change is not kept.
type widthKeep struct {
	m   map[string]fixed.Int26_6
	gen uint64
}

// drop lets every kept width go, the layers having changed.
func (w *widthKeep) drop() { w.m, w.gen = nil, w.gen+1 }

// keptWidth is the width kept for str, and the generation to keep a newly measured one under.
func (s *Stack) keptWidth(str string) (adv fixed.Int26_6, gen uint64, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	adv, ok = s.widths.m[str]
	return adv, s.widths.gen, ok
}

// keepWidth keeps str's width, measured in generation gen, unless the layers have changed since.
func (s *Stack) keepWidth(str string, adv fixed.Int26_6, gen uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if gen != s.widths.gen {
		return
	}
	if s.widths.m == nil || len(s.widths.m) >= widthKeepMost {
		s.widths.m = map[string]fixed.Int26_6{}
	}
	s.widths.m[str] = adv
}
