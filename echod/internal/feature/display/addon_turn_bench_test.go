//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// BenchmarkPackTurn is one frame of a turn page in an add-on's look on each Show screen: the page, its
// words and the pack's frame by time with a loud frame over it, the scaled frames already made, as
// every frame after the first of a turn is drawn. BenchmarkFaceTurn is the Face style beside it.
func BenchmarkPackTurn(b *testing.B) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"show5", 960, 480}, {"show8", 1280, 800}} {
		b.Run(sz.name, func(b *testing.B) {
			f := func(c color.RGBA) *image.RGBA {
				img := image.NewRGBA(image.Rect(0, 0, 240, 240))
				for i := 0; i < len(img.Pix); i += 4 {
					img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R/2, c.G/2, c.B/2, 128
				}
				return img
			}
			a, q := f(color.RGBA{79, 195, 247, 255}), f(color.RGBA{255, 255, 255, 255})
			v := &turnPackView{pack: addonapi.TurnPack{Place: addonapi.TurnAbove, Phases: map[string]addonapi.TurnPhase{
				addonapi.TurnListening: {Frames: []string{"a"}, FPS: 8, Loud: []string{"q", "q"}},
			}}, frames: map[string]*image.RGBA{"a": a, "q": q}, keys: map[*image.RGBA]string{a: "a", q: "q"}}
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, sz.w, sz.h)))
			level := make([]float64, eqBands)
			for i := range level {
				level[i] = 0.5
			}
			now := time.Now()
			s := scene{now: now, phase: "replying", heard: "What's the weather tomorrow?",
				reply: "Tomorrow will be sunny, with a high of 74 and a low of 51.", eq: &eqView{level: level, peak: level, phase: "replying"}}
			r.packTurnWith(s, v)
			b.ResetTimer()
			for range b.N {
				r.packTurnWith(s, v)
			}
		})
	}
}

func BenchmarkFaceTurn(b *testing.B) {
	for _, sz := range []struct {
		name string
		w, h int
	}{{"show5", 960, 480}, {"show8", 1280, 800}} {
		b.Run(sz.name, func(b *testing.B) {
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, sz.w, sz.h)))
			start := time.Now()
			s := faceTurnAt(start, 6)
			r.faceTurn(s)
			b.ResetTimer()
			for range b.N {
				r.faceTurn(s)
			}
		})
	}
}
