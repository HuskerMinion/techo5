//go:build !dot && !spot

package display

import (
	"errors"
	"fmt"
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// packTurn draws the whole turn page in an add-on's look (addon_turn.go): its pictures above the words,
// as the Orb is laid out, or beside them, as the Face is.
func (r *renderer) packTurn(s scene) {
	v := addonTurnPack(s.eq.style)
	if v == nil {
		r.equalizer(s)
		return
	}
	r.packTurnWith(s, v)
}

// packTurnWith draws the turn page in the look v.
func (r *renderer) packTurnWith(s scene, v *turnPackView) {
	ground := turnGround(s)
	fillCanvas(r.dst, ground)
	failed := s.failed != ""
	if v.pack.Place == addonapi.TurnBeside {
		top, bottom := r.s(headerH)+r.s(8), r.h-r.s(14)
		split := r.w * 42 / 100
		drawTurnPack(r.dst, image.Rect(r.s(16), top, split, bottom), v, s.eq.phase, failed, s.eq, s.now)
		left := split + r.s(24)
		lines := r.eqWords(s, bottom-top, r.w-r.margin-left)
		words := 0
		for _, l := range lines {
			words += l.lineH
		}
		r.eqTextAt(lines, top+max(0, (bottom-top-words)/2), bottom, left)
		return
	}
	top, bot, under, bottom, lines := r.eqLayout(s, 58)
	drawTurnPack(r.dst, image.Rect(r.s(40), top, r.w-r.s(40), bot), v, s.eq.phase, failed, s.eq, s.now)
	r.eqText(lines, bot+under, bottom)
}

// RenderTurnPack draws a turn in an add-on's look on a Show (show5 or show8) with the device's own
// layout code, in each phase (addonapi.TurnPhases) with words a turn would have: what the fake daemon
// writes as PNGs, so an author sees a look without a device. Loud frames are drawn at a middling voice;
// a phase played once is drawn at its end, one played over and over a little way in.
func RenderTurnPack(screen string, tf TurnPackFrames) (map[string]*image.RGBA, error) {
	size, ok := AddonScreens[screen]
	if !ok || screen == "spot" {
		return nil, fmt.Errorf("display: a turn look is drawn for show5 or show8, not %q", screen)
	}
	v := decodeTurnFrames("preview", tf)
	if v == nil {
		return nil, errors.New("display: a frame of the look does not decode")
	}
	heard, reply := "What's the weather tomorrow?", "Tomorrow will be sunny, with a high of 74 and a low of 51."
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	out := map[string]*image.RGBA{}
	for _, phase := range addonapi.TurnPhases {
		if base := turnOverBase(v.pack.Over); v.pack.OverPage() && base != "" {
			resetAddonTurnPhase()
			out[phase] = renderTurnPackOver(size, v, base, phase, heard, reply, start)
			continue
		}
		level := make([]float64, eqBands)
		for i := range level {
			level[i] = 0.55
		}
		s := scene{now: start, phase: phase, eq: &eqView{level: level, peak: level}}
		switch phase {
		case addonapi.TurnThinking:
			s.heard = heard
		case addonapi.TurnReplying:
			s.heard, s.reply = heard, reply
		case addonapi.TurnDone:
			s.phase, s.heard, s.reply = "lingering", heard, reply
		case addonapi.TurnFailed:
			s.phase, s.heard, s.failed = "lingering", heard, "no answer"
		}
		s.eq.phase = s.phase
		ph := v.pack.Phase(phase)
		addonTurn.mu.Lock()
		addonTurn.phase, addonTurn.since = phase, start
		addonTurn.mu.Unlock()
		s.now = start.Add(400 * time.Millisecond)
		if ph.Once && ph.FPS > 0 {
			s.now = start.Add(time.Duration(len(ph.Frames)) * time.Second / time.Duration(ph.FPS))
		}
		img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		newRenderer(img).packTurnWith(s, v)
		out[phase] = img
	}
	return out, nil
}

// TurnPackFrames is an add-on's look and its frames' bytes, as the host keeps them.
type TurnPackFrames = addonhost.TurnFrames
