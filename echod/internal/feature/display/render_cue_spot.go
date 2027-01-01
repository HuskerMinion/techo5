//go:build spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"math"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The Spot's cue (turn_cue.go): the rim says the turn as it always has (rim), over the face that was
// up rather than the conversation's, and the captions sit in a shaded band across the lower face.
// Over the night clock, which has no rim, a thin red one.

// captionTop is the captions' first baseline, low on the face where the circle is still wide;
// spotCaptionLines the most lines they take.
const (
	captionTop       = 330
	spotCaptionLines = 3
)

// captionShade is the band under the captions, as the Show's shade is under words over a picture.
var captionShade = color.RGBA{0x00, 0x00, 0x00, 0x90}

// cueFace is whether a cue goes over the face the frame drew: a face to be looked at (the clock, the
// photos, the light before an alarm, the music, the dashboard, the night clock), and not one that is
// waiting on an answer or has taken the face for something else, which says what it is doing itself.
func cueFace(s roundScene) bool {
	if s.cue == "" {
		return false
	}
	if s.nightClockFace() {
		return !s.ringing.any()
	}
	return s.call.Phase == phone.Idle && !s.ringing.any() && !s.pin.open && !s.setupAsking && !s.showVideoAsk &&
		!s.announceRecording && !s.showReminder && !s.showAnnouncement && !(s.showNotification && !s.showCamera) &&
		!(s.showAlert && !s.showCamera) && !s.sheetOpen && !s.showCamera && !s.showVolume && !s.menuOpen && !s.btPairing
}

// turnCue draws what a cue turn puts over the face. The rim is drawn again here, last, because a
// photo, the sunrise and the like paint the whole face, the rim drawn before them included.
func (r *roundRenderer) turnCue(s roundScene) {
	if !cueFace(s) {
		return
	}
	over := r.packOverViewFor(s) // an add-on's pictures over the face (render_pack_over_spot.go)
	switch {
	case s.failed != "" && !s.nightClockFace():
		r.rim(s) // the failed request's red, over a face that painted the rim out
	case !cueLit(s.cue):
	case s.nightClockFace():
		if !s.muted {
			pulse := 0.55 + 0.45*math.Sin(float64(s.now.UnixMilli())/180)
			r.arc(rimOut-mutedSoftWidth, rimOut, 0, 2*math.Pi, fade(nightRed, pulse))
		}
	default:
		if s.slideshowScreensaver != nil || s.slideshow != nil || s.sunrise > 0 {
			// Over a picture a dark ring goes under the rim, a little wider than it, so the listening
			// rim's pale pulse and the others read on a light photo as on the dark face.
			r.arc(rimIn-5, side/2, 0, 2*math.Pi, color.RGBA{0, 0, 0, 0xb0})
		}
		r.rim(s)
	}
	wordsNone := over != nil && over.pack.WordsNone()
	text, c := cueWords(s.cue, s.heard, s.reply), colText
	isReply := s.reply != "" && (s.cue == "replying" || s.cue == "lingering")
	if wordsNone {
		text = ""
	}
	failed := false
	if line := failedLine(s.failed); line != "" {
		// A request that failed: why, in the captions' place (turn_failed.go).
		text, c, failed = line, colTimer, true
	}
	packCaptions := over != nil && (s.turnOver || turnPageStyles[turnOverBase(over.pack.Over)])
	heading := ""
	if packCaptions && !failed {
		heading = turnPackHeading(&over.pack, s.cue)
	}
	hasStrip := text != "" || heading != ""
	if over != nil {
		// Under the captions, which are drawn after them: words are never behind a picture.
		r.packOverCue(s, over, hasStrip)
	} else if s.turnOver {
		// A built-in picture turn screen (Wave, Bars, VU, Orb, HAL 9000, Face) over a page opened
		// during this turn, drawn before the captions as an add-on's pictures are.
		r.turnOverCue(s, hasStrip)
	}
	if !hasStrip {
		return
	}
	if !failed && packCaptions && hasTurn2Style(over.pack) {
		r.captionsPackSpot(s, over, text, heading, isReply)
		return
	}
	if s.nightClockFace() {
		c = nightRed
	}
	strip := image.Rect(0, captionTop-30, side, captionTop+76)
	draw.Draw(r.dst, strip, image.NewUniform(captionShade), image.Point{}, draw.Over)
	r.setCaptionsAt(strip)
	r.paragraph(r.small, text, captionTop, c, spotCaptionLines)
}

// captionsPackSpot draws the Spot's cue captions strip styled by a turn2 pack.
func (r *roundRenderer) captionsPackSpot(s roundScene, v *turnPackView, text, heading string, isReply bool) {
	p := &v.pack
	night := s.nightClockFace()
	faces := turnPackFaces(r.faceKey(), p, 24, 26)
	face := r.small
	if faces.small != nil {
		face = faces.small
	}
	headFace := r.label
	if faces.head != nil {
		headFace = faces.head
	}
	spacing := spotLetterSpacing(p)
	ink := colText
	if night {
		ink = nightRed
	}
	if p.Words != nil && !p.Words.None {
		hex := p.Words.HeardColor
		if isReply {
			hex = p.Words.ReplyColor
		}
		ink = turnPackColor(hex, ink, night)
	}
	headCol := spotHeadingColor(s.cue, night)
	headBelow := p.Heading != nil && p.Heading.PositionOr() == addonapi.TurnHeadingBelow

	strip := image.Rect(0, captionTop-30, side, captionTop+76)
	draw.Draw(r.dst, strip, image.NewUniform(captionShade), image.Point{}, draw.Over)
	r.setCaptionsAt(strip)

	if heading == "" {
		r.paragraphSpaced(face, text, captionTop, ink, spotCaptionLines, spacing)
		return
	}
	if text == "" {
		y := captionTop + 14
		avail := chord(y-10) - 56
		r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
		return
	}
	if !headBelow {
		y := captionTop - 4
		avail := chord(y-10) - 56
		r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
		r.paragraphSpaced(face, text, y+28, ink, spotCaptionLines-1, spacing)
		return
	}
	y := r.paragraphSpaced(face, text, captionTop-4, ink, spotCaptionLines-1, spacing)
	avail := chord(y-10) - 56
	if avail > 40 {
		r.centered(headFace, r.clipToSpaced(headFace, heading, avail, 0), y, headCol)
	}
}

// longerSign is the sign of longer listening (turn_longer.go): the add-on's name and the time left under
// it, in the middle of the top of the face, inside the rim. It keeps where it was drawn, for a tap.
func (r *roundRenderer) longerSign(s roundScene) {
	if !s.longer.up() {
		r.setLongerAt(image.Rectangle{})
		return
	}
	const w, h, top = 200, 58, 24
	pill := image.Rect(center-w/2, top, center+w/2, top+h)
	c := colListening
	if s.nightClockFace() {
		c = nightRed
	}
	r.roundFill(pill, 20, captionDark, captionDark)
	r.centered(r.label, r.clipToSpaced(r.label, s.longer.addon, w-40, 0), top+24, c)
	r.centered(r.label, s.longer.time(), top+48, c)
	r.setLongerAt(pill)
}

// captionDark is the sign's ground: solid, as it goes over whatever is up.
var captionDark = color.RGBA{0x10, 0x10, 0x10, 0xff}
