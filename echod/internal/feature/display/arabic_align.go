//go:build !dot && !spot

package display

import (
	"golang.org/x/image/font"
	"golang.org/x/text/unicode/bidi"
)

// lineStartX aligns RTL text against the right margin.
func (r *renderer) lineStartX(face font.Face, text string) int {
	for _, ch := range text {
		prop, _ := bidi.LookupRune(ch)
		switch prop.Class() {
		case bidi.L:
			return r.margin
		case bidi.R, bidi.AL:
			return r.w - r.margin - r.width(face, text)
		}
	}
	return r.margin
}
