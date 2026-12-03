//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// goldenRing is a soft ring of light in c, a frame of an add-on's look as the sample add-on draws one.
func goldenRing(c color.RGBA, side int, r, a float64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	h := float64(side) / 2
	for y := range side {
		for x := range side {
			d := math.Hypot((float64(x)+0.5-h)/h, (float64(y)+0.5-h)/h)
			v := a * (math.Exp(-math.Pow((d-r)/0.04, 2)) + 0.3*math.Exp(-math.Pow((d-r)/0.14, 2)))
			v = math.Min(v, 1)
			img.SetRGBA(x, y, color.RGBA{uint8(float64(c.R) * v), uint8(float64(c.G) * v), uint8(float64(c.B) * v), uint8(255 * v)})
		}
	}
	return img
}

// An add-on's look on the Show 5 and the Show 8: above the words while it answers, and beside them
// while it listens.
func TestShowAddonTurnPreviews(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	heard := "What's the weather tomorrow?"
	reply := "Tomorrow will be sunny, with a high of 74 and a low of 51."
	blue, green := goldenRing(color.RGBA{79, 195, 247, 255}, 240, 0.62, 0.9), goldenRing(color.RGBA{105, 240, 174, 255}, 240, 0.62, 0.8)
	look := func(place string) *turnPackView {
		return &turnPackView{pack: addonapi.TurnPack{Place: place, Phases: map[string]addonapi.TurnPhase{
			addonapi.TurnListening: {Frames: []string{"blue"}, FPS: 1},
			addonapi.TurnReplying:  {Frames: []string{"green"}, FPS: 1},
		}}, frames: map[string]*image.RGBA{"blue": blue, "green": green}, keys: map[*image.RGBA]string{blue: "blue", green: "green"}}
	}
	listen, listenPk := eqVoice(0.62, 1)
	said, saidPk := eqVoice(0.95, 7)
	for _, c := range []struct {
		name, place string
		s           scene
	}{
		{"turn-addon-beside-listening", addonapi.TurnBeside, scene{now: at, phase: "listening", eq: &eqView{level: listen, peak: listenPk, phase: "listening"}}},
		{"turn-addon-above-replying", addonapi.TurnAbove, scene{now: at, phase: "replying", heard: heard, reply: reply, eq: &eqView{level: said, peak: saidPk, phase: "replying"}}},
	} {
		for _, sz := range []struct {
			name string
			w, h int
		}{{"show8", show8Wide, show8High}, {"show5", showWide, showHigh}} {
			addonTurn.mu.Lock()
			addonTurn.phase, addonTurn.since = "", time.Time{}
			addonTurn.mu.Unlock()
			img := image.NewRGBA(image.Rect(0, 0, sz.w, sz.h))
			newRenderer(img).packTurnWith(c.s, look(c.place))
			goldenSave(t, c.name+"-"+sz.name, img)
		}
	}
}
