package fonts

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"math/rand"
	"sync"
	"testing"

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
