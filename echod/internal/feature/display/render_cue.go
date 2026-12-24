//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"
	"math"
	"slices"

	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// The Show's cue (turn_cue.go): a band of the accent color along the top of the screen, with a
// microphone hanging from it while the device listens, and the captions in a shaded strip at the
// foot of the page.

// cueBand is the light's height, in the Show 5's pixels; cueGlow how far its soft edge reaches below
// it; captionLines the most lines the captions take.
const (
	cueBand      = 12
	cueGlow      = 10
	captionLines = 4
)

// cueOver is what of a cue goes over the page the frame drew. The light goes over a page that is there
// to be looked at, a card or a strip on it included, since those are in the middle and along the foot;
// the captions only where no card or strip of words is up. Over the controls along a page's foot - the
// music strip, the Now Playing transport, the Tessera page's dots - the captions sit above them
// (footAt), so those still take their taps. A page of its own with buttons on it, and the pages a tap
// opened, get neither: they say what they are doing themselves, as they do under the other turn
// screens, and the captions would be over what they take taps on.
func cueOver(s scene) (light, words bool) {
	if s.cue == "" {
		return false, false
	}
	if s.redClockFace() {
		// A ring under the night clock is stopped by a tap anywhere; nothing goes over that.
		return !s.ring.any(), !s.ring.any()
	}
	if s.call.Phase != phone.Idle || s.ring.any() || s.pin.open || s.setupAsking || s.showVideoAsk || s.bt.Pairing ||
		s.showWifi || s.showSheet || s.showCamera || s.showDrawer || s.showAlert || s.showCalendar || s.showRadar ||
		s.showWeather || s.announceRecording {
		return false, false
	}
	words = !s.showAnnouncement && !s.showReminder && !s.showNotification && s.popup == nil && !s.showVolume
	return true, words
}

// turnCue draws a cue turn over whatever the frame turned out to be.
func (r *renderer) turnCue(s scene) {
	rainbow := rainbowHere(s)
	if rainbow {
		r.rainbowTurn(s)
		if s.failed == "" {
			return
		}
		// Rainbow's card is for a turn it has been showing: a failure's line is the plain captions',
		// over it.
	}
	light, words := cueOver(s)
	over := r.packOverViewFor(s) // an add-on's pictures over the page (render_pack_over.go)
	wordsNone := over != nil && over.pack.WordsNone()
	packCaptions := over != nil && (s.turnOver || turnPageStyles[turnOverBase(over.pack.Over)])
	if over != nil && light && !rainbow {
		// Under the captions, which are drawn after them: words are never behind a picture.
		hasStrip := words && (s.failed != "" || !wordsNone || (packCaptions && turnPackHeading(&over.pack, s.cue) != ""))
		r.packOverCue(s, over, hasStrip)
	} else if s.turnOver && light && !rainbow {
		// A built-in picture turn screen (Wave, Bars, VU, Orb, HAL 9000, Face) over a page opened
		// during this turn, drawn before the light and captions as an add-on's pictures are.
		hasStrip := words && (s.failed != "" || cueWords(s.cue, s.heard, s.reply) != "")
		r.turnOverCue(s, hasStrip)
	}
	if light && cueLit(s.cue) && !rainbow {
		// The device's own light that it is listening, always, and over an add-on's pictures, so no
		// look (over the page alone, or placed over the light) can hide that the microphones are open.
		r.cueLight(s)
	}
	if line := failedLine(s.failed); line != "" {
		// A request that failed: why, in the captions' place and in the accent (turn_failed.go).
		if words {
			r.captions(s, line, amber)
		}
		return
	}
	if wordsNone {
		if packCaptions && words && turnPackHeading(&over.pack, s.cue) != "" {
			r.captionsPack(s, over, "", false)
		}
		return
	}
	text := cueWords(s.cue, s.heard, s.reply)
	isReply := s.reply != "" && (s.cue == "replying" || s.cue == "lingering")
	if packCaptions && hasTurn2Style(over.pack) && words && (text != "" || turnPackHeading(&over.pack, s.cue) != "") {
		r.captionsPack(s, over, text, isReply)
		return
	}
	if words && text != "" {
		r.captions(s, text, cream)
	}
}

// cueColor is the light's and the captions' color: the accent, and the night's red over the night
// clock, as the clock is.
func cueColor(s scene, day color.RGBA) color.RGBA {
	if s.redClockFace() {
		return nightRed
	}
	return day
}

// cueTop is where the band starts: the top edge, or under the console's top bar where LCARS drew it,
// around the home clock, where a band of the accent along the edge would be one more of its segments.
// Over the music, a dashboard or the photos there is no bar, and the band is along the edge.
func (r *renderer) cueTop() int {
	if r.lcarsDrawn {
		return r.s(lcarsEdge + lcarsBarH + 4)
	}
	return 0
}

// cueLight is the band: breathing while the device listens, with a microphone hanging from its
// middle so it cannot be taken for anything else; a soft stretch running along it while it thinks; and
// steady while it answers. A soft shadow under it keeps it apart from a bright photo, and the
// "microphone off" pill, when it is up, keeps its place in the middle.
func (r *renderer) cueLight(s scene) {
	c := cueColor(s, amber)
	top, h := r.cueTop(), r.s(cueBand)
	band := image.Rect(0, top, r.w, top+h)
	for i, n := 0, r.s(cueGlow); i < n; i++ {
		a := uint8(0x70 * (n - i) / n)
		draw.Draw(r.dst, image.Rect(0, band.Max.Y+i, r.w, band.Max.Y+i+1), image.NewUniform(color.RGBA{0, 0, 0, a}), image.Point{}, draw.Over)
	}
	since := float64(s.now.Sub(s.since).Milliseconds())
	switch s.cue {
	case "listening":
		// With the period of the listening title's bar (status): 1.6 s. The tab first, so the band
		// covers its top.
		if !s.longer.up() { // its sign says it, and hangs there
			r.cueMic(c, band)
		}
		k := 0.6 + 0.4*math.Sin(2*math.Pi*since/1600)
		draw.Draw(r.dst, band, image.NewUniform(color.Black), image.Point{}, draw.Src)
		draw.Draw(r.dst, band, image.NewUniform(faded(c, uint8(255*k))), image.Point{}, draw.Over)
	case "thinking":
		// A third of the width crossing the screen every two seconds, over the band at a quarter, its
		// ends soft so that a frame's step along reads as movement rather than a jump.
		draw.Draw(r.dst, band, image.NewUniform(color.Black), image.Point{}, draw.Src)
		draw.Draw(r.dst, band, image.NewUniform(faded(c, 0x50)), image.Point{}, draw.Over)
		seg := r.w / 3
		x0 := int(float64(r.w+seg)*math.Mod(since/2000, 1)) - seg
		for x := max(x0, 0); x < min(x0+seg, r.w); x++ {
			a := math.Sin(math.Pi * float64(x-x0) / float64(seg))
			draw.Draw(r.dst, image.Rect(x, band.Min.Y, x+1, band.Max.Y), image.NewUniform(faded(c, uint8(255*a))), image.Point{}, draw.Over)
		}
	default:
		draw.Draw(r.dst, band, image.NewUniform(c), image.Point{}, draw.Src)
	}
	// The header's pill goes back over the band: it says more than the band does. Muted, it is in the
	// middle where the device draws no microphone tab; with only a lost link to say, it hangs below the
	// tab, since a turn started then is about to fail for want of what the pill names.
	switch {
	case s.redClockFace():
	case s.micOffSaid():
		r.header(s)
	case s.linkDown != linkUp:
		r.headerAt(s, band.Max.Y+r.s(36)+r.s(8))
	}
}

// cueMic is the tab hanging from the middle of the band while the device listens, with a microphone on
// it: the band alone could be anything lit along the top of a page. Drawn before the band, which
// covers its rounded top.
func (r *renderer) cueMic(c color.RGBA, band image.Rectangle) {
	w, rad := r.s(44), r.s(10)
	// In the middle, clear of the weather and the badges in the corners. The "microphone off" pill is
	// there too, but only while muted, when the device does not listen.
	x := (r.w - w) / 2
	tab := image.Rect(x, band.Min.Y, x+w, band.Max.Y+r.s(36))
	r.roundShadow(tab, float64(rad), r.sf(8), r.s(3), 0.5)
	r.roundFill(tab, float64(rad), c, c)
	r.mdiIconIn("microphone", image.Rect(tab.Min.X, band.Max.Y, tab.Max.X, tab.Max.Y), 28, color.RGBA{0x14, 0x0e, 0x0a, 0xff})
}

// captions lays text over the foot of the page on a shaded strip, light on dark whatever the theme,
// as words over a photo are; red over the night clock. Above the controls along the foot when the page
// has them (footAt). A longer answer is cut after captionLines lines,
// the last ending in an ellipsis, and a word too long for a line is cut the same way. ink is the words'
// color by day.
func (r *renderer) captions(s scene, text string, ink color.RGBA) {
	width := r.w - 2*r.margin
	lines := r.wrap(r.small, text, width)
	if len(lines) > captionLines {
		lines = lines[:captionLines]
		lines[captionLines-1] = r.clipTo(r.small, lines[captionLines-1]+"…", width)
	}
	for i, l := range lines {
		lines[i] = r.clipTo(r.small, l, width)
	}
	lineH := r.s(42)
	bottom := r.h
	if r.footAt > 0 {
		bottom = r.footAt
	}
	top := bottom - len(lines)*lineH - r.s(16)
	strip := image.Rect(0, top, r.w, bottom)
	under := shade
	if s.redClockFace() {
		// Darker at night: red words over the red clock's digits are hard to tell apart.
		under = color.RGBA{0, 0, 0, 0xe0}
	}
	draw.Draw(r.dst, strip, image.NewUniform(under), image.Point{}, draw.Over)
	r.setCaptionsAt(strip)
	onPhoto(func() {
		rtl := isRTLText(text)
		c := cueColor(s, ink)
		y := top + r.s(36)
		for _, l := range lines {
			r.text(r.small, l, r.lineStartXDir(r.small, l, rtl), y, c)
			y += lineH
		}
	})
}

// captionsPack draws captions styled by a turn2 pack laid over Cue and captions: its heading, font,
// weight, color and letter spacing, dimming at night as captions do.
func (r *renderer) captionsPack(s scene, v *turnPackView, text string, isReply bool) {
	p := &v.pack
	width := r.w - 2*r.margin
	faces := turnPackFaces(r.faceKey(), p, r.s(34), r.s(42))
	face := r.small
	if faces.small != nil {
		face = faces.small
	}
	headFace := r.small
	if faces.head != nil {
		headFace = faces.head
	}
	spacing := 0
	if p.Words != nil && !p.Words.None && p.Words.LetterSpacing > 0 {
		spacing = r.s(p.Words.LetterSpacing)
	}
	heading := turnPackHeading(p, s.cue)
	headBelow := p.Heading != nil && p.Heading.PositionOr() == addonapi.TurnHeadingBelow
	if heading != "" {
		heading = r.clipToSpaced(headFace, heading, width, 0)
	}

	var lines []string
	if text != "" {
		maxLines := captionLines
		if heading != "" && maxLines > 1 {
			maxLines--
		}
		lines = r.wrapSpaced(face, text, width, spacing)
		if len(lines) > maxLines {
			lines = slices.Clone(lines[:maxLines])
			lines[maxLines-1] = r.clipToSpaced(face, lines[maxLines-1]+"…", width, spacing)
		}
		var clipped []string
		for i, l := range lines {
			c := r.clipToSpaced(face, l, width, spacing)
			if c != l {
				if clipped == nil {
					clipped = slices.Clone(lines)
				}
				clipped[i] = c
			}
		}
		if clipped != nil {
			lines = clipped
		}
	}
	totalLines := len(lines)
	if heading != "" {
		totalLines++
	}
	if totalLines == 0 {
		return
	}
	lineH := r.s(42)
	bottom := r.h
	if r.footAt > 0 {
		bottom = r.footAt
	}
	top := bottom - totalLines*lineH - r.s(16)
	strip := image.Rect(0, top, r.w, bottom)
	under := shade
	if s.redClockFace() {
		under = color.RGBA{0, 0, 0, 0xe0}
	}
	draw.Draw(r.dst, strip, image.NewUniform(under), image.Point{}, draw.Over)
	r.setCaptionsAt(strip)

	night := s.redClockFace() || nightNow(s.now)
	onPhoto(func() {
		var ink color.Color = cream
		headCol := amber
		if night {
			ink, headCol = nightRed, nightRed
		}
		if p.Words != nil && !p.Words.None {
			hex := p.Words.HeardColor
			if isReply {
				hex = p.Words.ReplyColor
			}
			if _, _, _, ok := addonapi.ParseHexColor(hex); ok {
				ink = chosenColor(turnPackColor(hex, cream, night))
			}
		}
		rtl := isRTLText(text)
		headRTL := isRTLText(heading)
		y := top + r.s(36)
		drawHeading := func() {
			if heading == "" {
				return
			}
			r.text(headFace, heading, r.lineStartXDir(headFace, heading, headRTL), y, headCol)
			y += lineH
		}
		if !headBelow {
			drawHeading()
		}
		for _, l := range lines {
			x := r.margin
			if rtl {
				if sp := lineSpacing(l, spacing); sp > 0 {
					x = r.w - r.margin - r.widthSpaced(face, l, sp)
				} else {
					x = r.lineStartXDir(face, l, true)
				}
			}
			r.textSpaced(face, l, x, y, ink, spacing)
			y += lineH
		}
		if headBelow {
			drawHeading()
		}
	})
}

// longerSign is the sign of longer listening (turn_longer.go): a microphone, the add-on's name and the
// time left, on a tab under the band, in the middle of the top edge. As wide at one second as at the
// next, and with nothing soft about it, so that a page kept and drawn on again (rainbowKept) shows only
// the newest. It keeps where it was drawn, for a tap.
func (r *renderer) longerSign(s scene) {
	if !s.longer.up() {
		r.setLongerAt(image.Rectangle{})
		return
	}
	icon, pad, h := r.s(26), r.s(12), r.s(40)
	clock := r.width(r.tiny, "0:00")
	name := r.clipTo(r.tiny, s.longer.addon, r.w/2-icon-clock-4*pad)
	w := icon + r.width(r.tiny, name) + clock + 4*pad
	x, y := (r.w-w)/2, r.cueTop()+r.s(cueBand)
	tab := image.Rect(x, y, x+w, y+h)
	c, ink := cueColor(s, amber), color.RGBA{0x14, 0x0e, 0x0a, 0xff}
	r.roundFill(tab, float64(r.s(10)), c, c)
	r.mdiIconIn("microphone", image.Rect(x+pad, y, x+pad+icon, y+h), 26, ink)
	base := y + r.s(28)
	onPhoto(func() {
		r.text(r.tiny, name, x+2*pad+icon, base, ink)
		r.text(r.tiny, s.longer.time(), x+w-pad-clock, base, ink)
	})
	r.setLongerAt(tab)
}
