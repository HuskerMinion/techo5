//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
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

// BenchmarkPackOverTurn is one frame of a turn with an add-on's look laid over the home page under Cue
// and captions on each Show screen, the light on and the answer's captions up: the page, the light,
// the shade, the pack's frame with a loud frame over it, and the captions. "cue-alone" is the same
// frame without the look, so the difference is what the look costs.
func BenchmarkPackOverTurn(b *testing.B) {
	config.Use(filepath.Join(b.TempDir(), "state.json"))
	for _, sz := range []struct {
		name string
		w, h int
	}{{"show5", 960, 480}, {"show8", 1280, 800}} {
		f := func(c color.RGBA) *image.RGBA {
			img := image.NewRGBA(image.Rect(0, 0, 240, 240))
			for i := 0; i < len(img.Pix); i += 4 {
				img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R/2, c.G/2, c.B/2, 128
			}
			return img
		}
		a, q := f(color.RGBA{79, 195, 247, 255}), f(color.RGBA{255, 255, 255, 255})
		for _, place := range []string{"", addonapi.TurnBeside, addonapi.TurnAbove} {
			name := sz.name + "/cue-alone"
			if place != "" {
				name = sz.name + "/look-" + place
			}
			b.Run(name, func(b *testing.B) {
				r := newRenderer(image.NewRGBA(image.Rect(0, 0, sz.w, sz.h)))
				if place != "" {
					r.packPreview = &turnPackView{pack: addonapi.TurnPack{Place: place, Over: addonapi.TurnOverCaptions, Phases: map[string]addonapi.TurnPhase{
						addonapi.TurnListening: {Frames: []string{"a"}, FPS: 8, Loud: []string{"q", "q"}},
					}}, frames: map[string]*image.RGBA{"a": a, "q": q}, keys: map[*image.RGBA]string{a: "a", q: "q"}}
				}
				now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
				s := scene{now: now, since: now, phase: "idle", cue: "replying", heard: "What's the weather tomorrow?",
					reply: "Tomorrow will be sunny, with a high of 74 and a low of 51."}
				r.draw(s)
				b.ResetTimer()
				for range b.N {
					r.draw(s)
				}
			})
		}
	}
}
