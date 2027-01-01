//go:build !dot && !spot

package display

import (
	"golang.org/x/image/font"
	"golang.org/x/text/unicode/bidi"
)

// isRTLText reports whether text's first strong directional character is right-to-left.
func isRTLText(text string) bool {
	for _, ch := range text {
		prop, _ := bidi.LookupRune(ch)
		switch prop.Class() {
		case bidi.L:
			return false
		case bidi.R, bidi.AL:
			return true
		}
	}
	return false
}

// lineStartX aligns a single-line string against the right margin when its base direction is RTL.
func (r *renderer) lineStartX(face font.Face, text string) int {
	return r.lineStartXDir(face, text, isRTLText(text))
}

// lineStartXDir aligns a wrapped line using its paragraph's base direction so an LTR tail wrapped
// inside an Arabic or Hebrew paragraph stays right-aligned with the rest of the paragraph.
func (r *renderer) lineStartXDir(face font.Face, text string, rtl bool) int {
	if rtl {
		return r.w - r.margin - r.width(face, text)
	}
	return r.margin
}
