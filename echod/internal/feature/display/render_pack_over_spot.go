//go:build spot

package display

import (
	"image"
	"time"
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

// packOverEvery is how often the face is drawn again for an add-on's pictures over a cue, when they
// are up and still moving: as fast as they play.
func (r *roundRenderer) packOverEvery(s roundScene) (time.Duration, bool) {
	if r.packOverView() == nil || !cueFace(s) {
		return 0, false
	}
	style := turnStyleValue()
	if !cueLit(s.cue) {
		ev := &eqView{style: style, phase: "lingering", night: s.nightClockFace()}
		if turnPackSettled(ev, s.failed != "", s.now) {
			return 0, false
		}
	}
	return turnPackEvery(style)
}
