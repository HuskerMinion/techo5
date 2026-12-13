//go:build !dot && !spot

package display

import (
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/rainbow"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on's look laid over the page (addonapi.TurnPack.Over): the page that is up stays, with the
// turn screen the look names drawn as it is (turnOverBase: the cue's light, the light and captions,
// Rainbow's glow and card; or nothing of the device's, for the page alone), and with it the add-on's
// pictures, drawn over the page: where the look's place puts them, or where the look itself says
// (addonapi.TurnAt). They are drawn after the page and never kept with it.
//
// Over Rainbow they come and go with its light, in the room above its card (TurnAbove) or at the right
// of the screen, the card moved to the left and narrower (TurnBeside). Over the cues they are up while
// the cue is: above, in the middle of the page between the light and the captions; beside, at its
// right.
//
// The Spot lays them over its face the same way (render_pack_over_spot.go).
//
// The page under them can be anything, a photo or a dashboard as bright as paper, so the pictures sit
// in a soft shade (TurnPack.Shade), darkest behind their middle and gone before its edge.

// packOverView is the add-on's look to lay over the page: the chosen one, when it asks and this
// device has the turn screen it names; or the one a preview is drawn for.
func (r *renderer) packOverView() *turnPackView {
	if r.packPreview != nil {
		return r.packPreview
	}
	style := turnStyleValue()
	if addonTurnOver(style) == "" {
		return nil
	}
	return addonTurnPack(style)
}

// packOverViewFor is packOverView, or for a turn drawn over an add-on's page opened during this turn
// (s.turnOver) the chosen add-on's pack even when it did not ask to be laid over a page.
func (r *renderer) packOverViewFor(s scene) *turnPackView {
	if v := r.packOverView(); v != nil {
		return v
	}
	if !s.turnOver {
		return nil
	}
	return addonTurnPack(turnStyleValue())
}

// packOverBeside is whether Rainbow's card moves to the left, for pictures at its right.
func (r *renderer) packOverBeside() bool {
	v := r.packOverView()
	return v != nil && v.pack.At == nil && v.pack.Place == addonapi.TurnBeside
}

// packOverWordsNone is whether the add-on's look laid over the page suppresses heard and reply text.
func (r *renderer) packOverWordsNone() bool {
	v := r.packOverView()
	return v != nil && v.pack.WordsNone()
}

// packOverAt is the square the look's own place (TurnAt) gives its pictures, kept on the screen.
func (r *renderer) packOverAt(a *addonapi.TurnAt) image.Rectangle {
	side := int(a.Size * float64(min(r.w, r.h)))
	side = min(max(side, turnSideStep), min(r.w, r.h))
	x := min(max(int(a.X*float64(r.w))-side/2, 0), r.w-side)
	y := min(max(int(a.Y*float64(r.h))-side/2, 0), r.h-side)
	return image.Rect(x, y, x+side, y+side)
}

// squareIn is the largest square room holds, in the middle of it.
func squareIn(room image.Rectangle) image.Rectangle {
	side := min(room.Dx(), room.Dy())
	cx, cy := (room.Min.X+room.Max.X)/2, (room.Min.Y+room.Max.Y)/2
	return image.Rect(cx-side/2, cy-side/2, cx-side/2+side, cy-side/2+side)
}

// packOverRainbow draws the add-on's pictures over Rainbow's turn, if a look asks for it and Rainbow's
// light is on; card is where Rainbow drew its card this frame.
func (r *renderer) packOverRainbow(s scene, card image.Rectangle) {
	v := r.packOverView()
	if v == nil {
		return
	}
	var band image.Rectangle
	switch {
	case v.pack.At != nil:
		band = r.packOverAt(v.pack.At)
	case v.pack.Place == addonapi.TurnBeside:
		band = squareIn(rainbow.RoomBeside(r.w, r.h))
	default:
		band = squareIn(rainbow.RoomAbove(r.w, r.h))
	}
	// The turn's own phase; once it is over, as the light goes out, the look's done or failed.
	phase := s.cue
	if !cueLit(phase) {
		phase = "lingering"
	}
	r.packOverDraw(s, v, band, phase, false, card, r.rainbow.Light())
}

// packOverCue draws the add-on's pictures over a cue's turn (turnCue): while the cue is up, with the
// captions (words) or without.
func (r *renderer) packOverCue(s scene, v *turnPackView, words bool) {
	if s.cue == "" {
		return
	}
	band := r.packOverRoom(v, words && (s.turnOver || s.failed != "" || turnPageStyles[turnOverBase(v.pack.Over)]))
	night := s.redClockFace() || nightNow(s.now)
	r.packOverDraw(s, v, band, s.cue, night, image.Rectangle{}, 1)
}

// turnOverCue draws a built-in picture turn screen (Wave, Bars, VU meters, Orb, HAL 9000, Face) over
// an add-on's page that opened during this turn, shaded behind it as an add-on's pictures are
// (packOverCue). Classic has no picture and draws nothing here; add-on looks go through packOverCue.
func (r *renderer) turnOverCue(s scene, captions bool) {
	if s.cue == "" {
		return
	}
	style := turnStyleValue()
	if style == "" || addonTurnPack(style) != nil {
		return
	}
	top := r.cueTop() + r.s(cueBand+36+12)
	foot := r.h
	if r.footAt > 0 {
		foot = r.footAt
	}
	bottom := foot - r.s(24)
	if captions {
		bottom = foot - r.s(2*42+16+12)
	}
	if bottom-top < turnSideStep {
		return
	}
	night := s.redClockFace() || nightNow(s.now)
	ev := eqFor(s.cue, night, s.now)
	ev.wave = style == "wave"
	switch style {
	case "face":
		// On the right, as a TurnBeside pack is laid over a page, leaving the page's left side clear.
		side := min(bottom-top, r.w*38/100)
		x := r.w - r.margin - side
		y := (top + bottom - side) / 2
		band := image.Rect(x, y, x+side, y+side)
		turnShade(r.dst, band.Inset(-band.Dx()/5), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		drawFace(r.dst, band, ev, s.now, eqGround)
	case "orb", "hal":
		band := squareIn(image.Rect(r.w/4, top, r.w-r.w/4, bottom))
		turnShade(r.dst, band.Inset(-band.Dx()/5), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		if style == "orb" {
			drawOrb(r.dst, band, ev, s.cue, s.now)
		} else {
			drawHAL(r.dst, band, ev, s.cue, s.now)
		}
	default:
		// Wave, Bars and VU meters are wide: a centered strip between the light and the captions.
		h := min(bottom-top, r.h*36/100)
		y := (top + bottom - h) / 2
		band := image.Rect(r.w/6, y, r.w-r.w/6, y+h)
		switch style {
		case "wave":
			if r.wb == nil {
				r.wb = &waveBuf{}
			}
			pad := r.s(20)
			turnShade(r.dst, band.Inset(-pad), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
			drawWave(r.dst, r.wb, band, pad, ev, eqGround, s.now, max(2, r.s(5)/2), 0)
		case "vu":
			turnShade(r.dst, band.Inset(-r.s(24)), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
			drawVU(r.dst, band, ev, eqGround)
		default:
			turnShade(r.dst, band.Inset(-r.s(24)), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
			drawBars(r.dst, band, ev, eqGround, max(1, r.s(2)), r.s(4))
		}
	}
}

// packOverRoom is where the look's pictures go over a cue's turn: where the look says, or a square
// between the light with its microphone and the foot of the page, where the captions go when there
// are some (two lines' room is left; a longer answer's strip is drawn over the pictures' foot): in the
// middle across the page (TurnAbove) or at its right (TurnBeside).
func (r *renderer) packOverRoom(v *turnPackView, captions bool) image.Rectangle {
	if v.pack.At != nil {
		return r.packOverAt(v.pack.At)
	}
	top := r.cueTop() + r.s(cueBand+36+12)
	foot := r.h
	if r.footAt > 0 {
		foot = r.footAt
	}
	bottom := foot - r.s(24)
	if captions {
		bottom = foot - r.s(2*42+16+12)
	}
	if bottom-top < turnSideStep {
		return image.Rectangle{}
	}
	if v.pack.Place == addonapi.TurnBeside {
		side := min(bottom-top, r.w*38/100)
		x := r.w - r.margin - side
		y := (top + bottom - side) / 2
		return image.Rect(x, y, x+side, y+side)
	}
	return squareIn(image.Rect(r.w/4, top, r.w-r.w/4, bottom))
}

// packOverDraw draws the look's pictures for phase in band, shown alpha of the way (0 to 1), over the
// shade behind them; except (Rainbow's card) is left unshaded.
func (r *renderer) packOverDraw(s scene, v *turnPackView, band image.Rectangle, phase string, night bool, except image.Rectangle, alpha float64) {
	if alpha < 0.01 || band.Empty() {
		return
	}
	turnShade(r.dst, band.Inset(-band.Dx()/5), alpha*v.pack.ShadeOr(), 0.4, except)
	drawTurnPackFaded(r.dst, band, v, phase, s.failed != "", eqFor(phase, night, s.now), s.now, alpha)
}

// packOverEvery is how often the frame is drawn again for an add-on's pictures (or a built-in turn
// screen's picture over a mid-turn add-on page) over a cue, when they are up and still moving: as fast
// as they play. Rainbow keeps its own pace, which is no slower.
func (r *renderer) packOverEvery(s scene) (time.Duration, bool) {
	if s.cue == "" || rainbowHere(s) {
		return 0, false
	}
	if light, _ := cueOver(s); !light {
		return 0, false
	}
	style := turnStyleValue()
	if r.packOverViewFor(s) != nil {
		if !cueLit(s.cue) {
			ev := &eqView{style: style, phase: "lingering", night: s.redClockFace() || nightNow(s.now)}
			if turnPackSettled(ev, s.failed != "", s.now) {
				return 0, false
			}
		}
		return turnPackEvery(style)
	}
	if !s.turnOver || style == "" {
		return 0, false
	}
	if !cueLit(s.cue) {
		ev := eqFor("lingering", s.redClockFace() || nightNow(s.now), s.now)
		if ev.quiet && faceSettled(ev) {
			return 0, false
		}
	}
	if style == "wave" || style == "orb" || style == "face" {
		return waveFrame, true
	}
	return eqFrame, true
}

// renderTurnPackOver draws a turn in the look v, which asks to be laid over a page, with the built-in
// turn screen base (turnOverBase), in phase on a screen of size: the home page, the turn screen over
// it as a turn brings it, and the look's pictures with them. Rainbow moves from frame to frame, so
// under it the turn is played up to the moment drawn: listening, thinking and replying a little way
// in, done and failed as the light begins to go out after an answer. Under a cue with no captions
// nothing is left of a turn once the answer is said, so done and failed are the page alone.
func renderTurnPackOver(size image.Point, v *turnPackView, base, phase, heard, reply string, start time.Time) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
	r := newRenderer(img)
	r.packPreview = v
	if base != "rainbow" {
		s := scene{now: start.Add(1500 * time.Millisecond), since: start, phase: "idle"}
		captions := turnPageStyles[base]
		switch phase {
		case addonapi.TurnListening:
			s.cue = "listening"
		case addonapi.TurnThinking:
			s.cue, s.heard = "thinking", heard
		case addonapi.TurnReplying:
			s.cue, s.heard, s.reply = "replying", heard, reply
		default:
			if captions {
				s.cue, s.heard, s.reply = "lingering", heard, reply
			}
			if phase == addonapi.TurnFailed {
				s.failed = "no answer"
			}
		}
		if !captions {
			s.heard, s.reply = "", ""
		}
		turnPackFrames(v, turnPackPhase(s.cue, s.failed != ""), 0, false, start) // the phase began at start
		r.draw(s)
		return img
	}
	// The page under the turn, drawn once by a renderer of its own: with the look chosen on the device
	// the page's frame moves Rainbow on itself, and the turn played here must not be moved twice.
	page := image.NewRGBA(img.Rect)
	newRenderer(page).draw(scene{now: start, phase: "idle"})
	type step struct {
		cue   string
		lasts time.Duration
	}
	var steps []step
	switch phase {
	case addonapi.TurnListening:
		steps = []step{{"listening", 1500 * time.Millisecond}}
	case addonapi.TurnThinking:
		steps = []step{{"listening", time.Second}, {"thinking", 900 * time.Millisecond}}
	case addonapi.TurnReplying:
		steps = []step{{"listening", time.Second}, {"thinking", 500 * time.Millisecond}, {"replying", 1200 * time.Millisecond}}
	default:
		steps = []step{{"listening", time.Second}, {"thinking", 500 * time.Millisecond}, {"replying", time.Second}, {"lingering", 150 * time.Millisecond}}
	}
	now := start
	for _, st := range steps {
		for end := now.Add(st.lasts); now.Before(end); now = now.Add(50 * time.Millisecond) {
			s := scene{now: now, phase: "idle", cue: st.cue}
			t := rainbow.Turn{Phase: st.cue}
			switch st.cue {
			case "listening":
				t.Level = 0.55
			case "thinking":
				s.heard, t.Heard = heard, heard
			default:
				s.heard, s.reply, t.Heard, t.Reply, t.Said, t.Level = heard, reply, heard, reply, 0.5, 0.55
			}
			if phase == addonapi.TurnFailed && st.cue == "lingering" {
				s.failed = "no answer"
			}
			r.rainbow.Prepare(r.w, r.h)
			r.rainbow.SetAside(r.packOverBeside())
			r.rainbow.Begin(r.w, r.h, now, t)
			copy(img.Pix, page.Pix)
			at := r.rainbow.Finish(r.dst, rainbow.Faces{Heard: r.tiny, Reply: r.small})
			r.packOverRainbow(s, at)
		}
	}
	return img
}
