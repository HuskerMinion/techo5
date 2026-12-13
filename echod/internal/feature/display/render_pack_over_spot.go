//go:build spot

package display

import (
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// An add-on's look laid over the Spot's face (addonapi.TurnPack.Over, render_pack_over.go): the face
// that is up stays, the cue is drawn as it is (the rim, and the captions across the lower face when
// the look names them), and the look's pictures are drawn over the face while the cue is up. The round
// face has one room for them, in its middle above the captions, whichever place the look gives, as on
// the turn's own face; a look's own place (TurnAt) is taken as on a Show. The rim is the Spot's own and says every turn, so a
// look over the page alone (TurnOverPage) has it too, and only the captions are left out. The Spot has no Rainbow, so
// a look over it is drawn on the turn's own face.

// The room for the pictures on the face: from under the top of the rim to above the captions' band, or
// to as far above the foot when there are no captions.
const (
	packOverTop  = 84
	packOverFoot = side - packOverTop
)

// packOverView is the add-on's look to lay over the face: the chosen one, when it asks and the Spot
// has the turn screen it names.
func (r *roundRenderer) packOverView() *turnPackView {
	style := turnStyleValue()
	if addonTurnOver(style) == "" {
		return nil
	}
	return addonTurnPack(style)
}

// packOverViewFor is packOverView, or for a turn drawn over an add-on's page opened during this turn
// (s.turnOver) the chosen add-on's pack even when it did not ask to be laid over a face.
func (r *roundRenderer) packOverViewFor(s roundScene) *turnPackView {
	if v := r.packOverView(); v != nil {
		return v
	}
	if !s.turnOver {
		return nil
	}
	return addonTurnPack(turnStyleValue())
}

// packOverRoom is the square the look's pictures are drawn in: where the look says, kept on the face's
// square, or in the middle of the face, above the captions when there are some.
func packOverRoom(v *turnPackView, captions bool) image.Rectangle {
	if a := v.pack.At; a != nil {
		s := min(max(int(a.Size*side), turnSideStep), side)
		x := min(max(int(a.X*side)-s/2, 0), side-s)
		y := min(max(int(a.Y*side)-s/2, 0), side-s)
		return image.Rect(x, y, x+s, y+s)
	}
	bottom := packOverFoot
	if captions {
		bottom = captionTop - 30 - 10
	}
	s := bottom - packOverTop
	return image.Rect(side/2-s/2, packOverTop, side/2-s/2+s, packOverTop+s)
}

// packOverCue draws the look's pictures over a cue's turn (turnCue), before the captions.
func (r *roundRenderer) packOverCue(s roundScene, v *turnPackView, captions bool) {
	band := packOverRoom(v, captions)
	turnShade(r.dst, band.Inset(-band.Dx()/5), v.pack.ShadeOr(), 0.4, image.Rectangle{})
	drawTurnPack(r.dst, band, v, s.cue, s.failed != "", eqFor(s.cue, s.nightClockFace(), s.now), s.now)
}

// turnOverCue draws a built-in picture turn screen (Wave, Bars, VU meters, Orb, HAL 9000, Face) over
// an add-on's page that opened during this turn, shaded behind it as an add-on's pictures are
// (packOverCue). Classic has no picture and draws nothing here; add-on looks go through packOverCue.
func (r *roundRenderer) turnOverCue(s roundScene, captions bool) {
	if s.cue == "" {
		return
	}
	style := turnStyleValue()
	if style == "" || addonTurnPack(style) != nil {
		return
	}
	ev := eqFor(s.cue, s.nightClockFace(), s.now)
	ev.wave = style == "wave"
	switch style {
	case "orb", "hal", "face":
		bottom := packOverFoot
		if captions {
			bottom = captionTop - 30 - 10
		}
		sideLen := bottom - packOverTop
		band := image.Rect(side/2-sideLen/2, packOverTop, side/2-sideLen/2+sideLen, packOverTop+sideLen)
		turnShade(r.dst, band.Inset(-band.Dx()/5), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		switch style {
		case "orb":
			drawOrb(r.dst, band, ev, s.cue, s.now)
		case "hal":
			drawHAL(r.dst, band, ev, s.cue, s.now)
		default:
			drawFace(r.dst, band, ev, s.now, colBackground)
		}
	case "wave":
		if r.wb == nil {
			r.wb = &waveBuf{}
		}
		turnShade(r.dst, turnWaveBand.Inset(-turnWavePad), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		drawWave(r.dst, r.wb, turnWaveBand, turnWavePad, ev, colBackground, s.now, 2, 0.22)
	case "vu":
		turnShade(r.dst, turnBarsBand.Inset(-20), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		drawVU(r.dst, turnBarsBand, ev, colBackground)
	default:
		turnShade(r.dst, turnBarsBand.Inset(-20), addonapi.DefaultTurnShade, 0.4, image.Rectangle{})
		drawBars(r.dst, turnBarsBand, ev, colBackground, 1, 3)
	}
}

// packOverEvery is how often the face is drawn again for an add-on's pictures (or a built-in turn
// screen's picture over a mid-turn add-on page) over a cue, when they are up and still moving: as fast
// as they play.
func (r *roundRenderer) packOverEvery(s roundScene) (time.Duration, bool) {
	if !cueFace(s) {
		return 0, false
	}
	style := turnStyleValue()
	if r.packOverViewFor(s) != nil {
		if !cueLit(s.cue) {
			ev := &eqView{style: style, phase: "lingering", night: s.nightClockFace()}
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
		ev := eqFor("lingering", s.nightClockFace(), s.now)
		if ev.quiet && faceSettled(ev) {
			return 0, false
		}
	}
	if style == "wave" || style == "orb" || style == "face" {
		return waveFrame, true
	}
	return eqFrame, true
}
