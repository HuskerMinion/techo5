package main

import (
	"bytes"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	_ "image/jpeg" // a turn frame may be a JPEG

	_ "golang.org/x/image/webp" // or a WebP

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeTurn is the fake's side of add-on turn styles (serve.Turn): it says what the pack holds and
// decodes every frame as the device would, so a frame the device would refuse shows here.
type fakeTurn struct{ d *fake }

func (f fakeTurn) TurnChanged(id string) {
	tf, ok := f.d.srv.TurnPack(id)
	if !ok {
		f.d.say("the turn look is gone; turns look Classic")
		return
	}
	var phases []string
	for _, p := range addonapi.TurnPhases {
		if _, own := tf.Pack.Phases[p]; !own {
			phases = append(phases, p+" (borrowed)")
			continue
		}
		phases = append(phases, p)
	}
	for _, n := range tf.Pack.Names() {
		if f.d.srv.NoTurnScreen {
			break // a Dot lets the frames go: only the ring is kept
		}
		fb, ok := tf.Frames[n]
		if !ok {
			f.d.say("the turn look names the frame %q, which is gone; the device would draw Classic", n)
			return
		}
		if _, _, err := image.Decode(bytes.NewReader(fb.Data)); err != nil {
			f.d.say("the turn frame %q does not decode (%v); the device would draw Classic", n, err)
			return
		}
	}
	if len(tf.Pack.Phases) > 0 && !f.d.srv.NoTurnScreen {
		where := tf.Pack.Place
		if tf.Pack.OverPage() {
			where += " over " + tf.Pack.Over
		}
		f.d.say("the turn look is set: %s, %d frames, %d of %d bytes; phases %s", where, len(tf.Frames),
			f.d.srv.TurnUsed(id), addonapi.MaxTurnBudget, strings.Join(phases, ", "))
		f.draw(tf)
	}
	if len(tf.Pack.Ring) > 0 {
		var ring []string
		for _, p := range addonapi.RingPhases {
			r, own := tf.Pack.Ring[p]
			if !own {
				ring = append(ring, p+" (borrowed)")
				continue
			}
			ring = append(ring, fmt.Sprintf("%s %d frames at %d a second", p, len(r.Frames), r.FPS))
		}
		f.d.say("the ring look is set: %s", strings.Join(ring, ", "))
	}
}

// draw writes each phase of the look, as a Show draws it, beside the -png path: NAME-turn-PHASE.png.
func (f fakeTurn) draw(tf serve.TurnFrames) {
	d := f.d
	if d.draw.to == "" {
		return
	}
	screen := d.draw.size
	if screen == "" || screen == "spot" {
		screen = "show8"
	}
	imgs, err := display.RenderTurnPack(screen, tf)
	if err != nil {
		d.say("the turn look could not be drawn: %v", err)
		return
	}
	ext := filepath.Ext(d.draw.to)
	for _, phase := range addonapi.TurnPhases {
		path := strings.TrimSuffix(d.draw.to, ext) + "-turn-" + phase + ext
		w, err := os.Create(path)
		if err == nil {
			err = png.Encode(w, imgs[phase])
			if cerr := w.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			d.say("the turn look could not be written: %v", err)
			return
		}
	}
	d.say("drew the turn look's phases, as a %s draws them, to %s", screen, strings.TrimSuffix(d.draw.to, ext)+"-turn-*"+ext)
}
