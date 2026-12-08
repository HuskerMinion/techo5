package fonts

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math/rand"
	"sync"
	"testing"

	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// Text drawn with the masks a Stack keeps is the very text drawing each glyph afresh gives, at dots of
// every fraction of a pixel, in every font on offer, bold and not.
func TestKeptGlyphsAreTheGlyphsDrawn(t *testing.T) {
	rng := rand.New(rand.NewSource(3))
	words := []string{"Dining 21.5°", "Hey Nova · On 54%", "Ăâîșț ÄÖÜß ç ñ", "Radio — Cameras", "WWW iii 0123456789"}
	for _, value := range []string{"", "inter", "opensans"} {
		for _, bold := range []bool{false, true} {
			f, err := Face(value, bold, 21)
			if err != nil {
				t.Fatalf("%q: %v", value, err)
			}
			var keep *glyphKeep
			var lock *sync.Mutex
			switch v := f.(type) {
			case *Stack:
				keep, lock = &v.glyphs, &v.mu
			case watched:
				keep, lock = &v.kept.glyphKeep, &v.kept.mu
			default:
				t.Fatalf("%q bold %v: Face is a %T", value, bold, f)
			}
			for i := 0; i < 200; i++ {
				w := words[rng.Intn(len(words))]
				dot := fixed.Point26_6{X: fixed.Int26_6(rng.Intn(300*64) + 64), Y: fixed.Int26_6(rng.Intn(60*64) + 30*64)}
				kept := image.NewRGBA(image.Rect(0, 0, 420, 100))
				fresh := image.NewRGBA(kept.Rect)
				ink := image.NewUniform(color.RGBA{0xf5, 0xf0, 0xe8, 0xff})
				draw.Draw(kept, kept.Rect, image.Black, image.Point{}, draw.Src)
				draw.Draw(fresh, fresh.Rect, image.Black, image.Point{}, draw.Src)
				DrawString(kept, ink, f, dot, w)
				lock.Lock()
				keep.drop()
				lock.Unlock()
				DrawString(fresh, ink, f, dot, w)
				if !bytes.Equal(kept.Pix, fresh.Pix) {
					t.Fatalf("%q bold %v: %q at %v differs kept from fresh", value, bold, w, dot)
				}
				lock.Lock()
				n := len(keep.m)
				lock.Unlock()
				if n == 0 {
					t.Fatalf("%q bold %v: nothing kept", value, bold)
				}
			}
		}
	}
}

// A character no font has is drawn as its .notdef box frame after frame, not as a solid block once its
// glyph was kept.
func TestAMissingCharacterIsDrawnAlikeEveryTime(t *testing.T) {
	for _, value := range []string{"", "inter"} {
		f, err := Face(value, false, 21)
		if err != nil {
			t.Fatalf("%q: %v", value, err)
		}
		draw1 := func() []byte {
			img := image.NewRGBA(image.Rect(0, 0, 200, 60))
			draw.Draw(img, img.Rect, image.Black, image.Point{}, draw.Src)
			DrawString(img, image.White, f, fixed.P(10, 40), "a\U0010FFFD\u4e2db")
			return img.Pix
		}
		first, second, third := draw1(), draw1(), draw1()
		if !bytes.Equal(first, second) || !bytes.Equal(second, third) {
			t.Errorf("%q: a missing character drawn again is not as it was drawn first", value)
		}
	}
}

// reusingFace is a font.Face whose Glyph reuses one shared *image.Alpha scratch buffer (with a
// non-zero maskp) across calls, as opentype.Face does.
type reusingFace struct {
	font.Face
	buf *image.Alpha
}

func (f *reusingFace) Glyph(dot fixed.Point26_6, r rune) (image.Rectangle, image.Image, image.Point, fixed.Int26_6, bool) {
	fill := byte(r)
	for i := range f.buf.Pix {
		f.buf.Pix[i] = fill
	}
	whole := image.Pt(dot.X.Floor(), dot.Y.Floor())
	dr := image.Rect(whole.X, whole.Y, whole.X+4, whole.Y+4)
	return dr, f.buf, image.Pt(2, 3), fixed.I(4), true
}

// On a cache miss, glyph returns the copied mask (with zero maskp) rather than the face's own
// reusable buffer, so a subsequent Glyph call cannot overwrite the mask a caller is drawing from.
func TestGlyphCacheMissReturnsOwnedMask(t *testing.T) {
	ff := &reusingFace{buf: image.NewAlpha(image.Rect(0, 0, 12, 12))}
	var g glyphKeep

	drA, maskA, maskpA, _, okA := g.glyph(ff, fixed.P(10, 20), 'A')
	if !okA {
		t.Fatal("cache miss for 'A' returned ok=false")
	}
	if maskpA != (image.Point{}) {
		t.Fatalf("cache miss returned maskp %v, want zero", maskpA)
	}
	alphaA, ok := maskA.(*image.Alpha)
	if !ok {
		t.Fatalf("cache miss mask is %T, want *image.Alpha", maskA)
	}
	if alphaA == ff.buf {
		t.Fatal("cache miss returned the face's shared scratch buffer")
	}
	if alphaA.Rect != image.Rect(0, 0, drA.Dx(), drA.Dy()) {
		t.Fatalf("cache miss mask rect = %v, want %v", alphaA.Rect, image.Rect(0, 0, drA.Dx(), drA.Dy()))
	}

	// Next glyph overwrites ff.buf; maskA must keep 'A''s pixels untouched.
	_, _, _, _, _ = g.glyph(ff, fixed.P(10, 20), 'B')
	for i, px := range alphaA.Pix {
		if px != byte('A') {
			t.Fatalf("maskA pixel %d overwritten: got 0x%02x, want 0x%02x", i, px, byte('A'))
		}
	}
}
