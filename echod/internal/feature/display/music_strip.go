//go:build !dot && !spot

package display

import (
	"image"
	"image/draw"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// The music strip: once music has played a while, the Show goes back to its clock - photos and all -
// with the music in a strip across the foot: the song, back, play or pause, forward, and an X that
// stops it. A tap on the song brings the full page back for a while. How soon, or never, is a setting.

// setMusicStrip is the settings screen's choice.
func (d *Display) setMusicStrip(i int) { setStrip(d.strip, i) }

// stripDue reports whether the music goes in the strip rather than on the full page: a page put away
// by a swipe always does when the strip is on, one put away by the quiet does until the music has been
// quiet for stripQuietAway, "Strip at once" always does unless the full page was explicitly opened
// (a tap on the strip's song or showMusicPage), and the timed choices do once their seconds have gone
// by for the track. Called with d.mu held.
func (d *Display) stripDue(now time.Time, rd home.Radio, page bool) bool {
	secs := config.Get().Screen.MusicStrip
	if secs <= 0 {
		return false
	}
	if key := rd.Title + "\x00" + rd.Now; key != d.stripKey {
		d.stripKey, d.stripSince = key, now
	}
	if !page {
		return !d.awayQuiet || now.Sub(d.musicQuiet.since) < stripQuietAway
	}
	if now.Before(d.stripFullUntil) {
		return false
	}
	if secs == stripAtOnce {
		return true
	}
	return now.Sub(d.stripSince) >= time.Duration(secs)*time.Second
}

// applyStripLocked hands a frame's music to the strip when stripDue says so. Under the sunrise light
// no strip is drawn so taps on an invisible strip cannot act; "Strip at once" still clears the full
// page there so it never takes over under the sunrise light either. Called with d.mu held.
func (d *Display) applyStripLocked(s *scene, now time.Time, sunrise bool) {
	if !d.stripDue(now, s.radio, s.nowPlaying) {
		return
	}
	if !sunrise {
		s.nowPlaying, s.strip = false, true
	} else if config.Get().Screen.MusicStrip == stripAtOnce {
		s.nowPlaying = false
	}
}

// stripQuietAway is how long a paused track stays in the strip, for a tap on play, before it goes too:
// Music Assistant leaves a cleared queue's last track paused and named, which looks the same as a pause
// (#150).
const stripQuietAway = 10 * time.Minute

// stripRect is the strip, across the foot of the panel.
func (r *renderer) stripRect() image.Rectangle {
	return image.Rect(r.s(24), r.h-r.s(108), r.w-r.s(24), r.h-r.s(14))
}

// stripButtons are the strip's controls: back, play or pause, forward, and the X at its right. The round
// buttons sit at the strip's right end, the speaker just clear of the X's corner and the Library before it
// when the strip has one (library), so the song's words have all the room to their left.
func (r *renderer) stripButtons(library bool) (back, play, next, closeX image.Rectangle) {
	b := r.stripRect()
	cr := r.s(17)
	cx, ccy := b.Max.X-r.s(26), b.Min.Y+r.s(24)
	closeX = image.Rect(cx-cr, ccy-cr, cx+cr, ccy+cr)
	cy := (b.Min.Y + b.Max.Y) / 2
	rad, gap := r.s(33), r.s(86)
	at := func(cx int) image.Rectangle { return image.Rect(cx-rad, cy-rad, cx+rad, cy+rad) }
	// next is one step before the speaker, or two with the Library between them.
	nx := r.stripVolume().Min.X + rad - gap
	if library {
		nx -= gap
	}
	back, play, next = at(nx-2*gap), at(nx-gap), at(nx)
	return back, play, next, closeX
}

// stripCloseHit is where a tap ends the music from the strip: the X and the corner of the strip it sits
// in, a finger's width rather than the mark's. The X alone is 34 px on a Show 5, about 4 mm.
func (r *renderer) stripCloseHit() image.Rectangle {
	b := r.stripRect()
	cr, cx, ccy := r.s(17), b.Max.X-r.s(26), b.Min.Y+r.s(24)
	return image.Rect(cx-cr-r.s(14), b.Min.Y, b.Max.X, ccy+cr+r.s(14))
}

// stripVolume is the strip's speaker, which opens the volume slider: the last of the round buttons, a
// little clear of where a tap takes the X.
func (r *renderer) stripVolume() image.Rectangle {
	b := r.stripRect()
	cy := (b.Min.Y + b.Max.Y) / 2
	rad := r.s(33)
	vx := r.stripCloseHit().Min.X - r.s(8) - rad
	return image.Rect(vx-rad, cy-rad, vx+rad, cy+rad)
}

// stripLibrary is the strip's Library button, back to the music library: round like the others, one
// step before the speaker.
func (r *renderer) stripLibrary() image.Rectangle {
	return r.stripVolume().Add(image.Pt(-r.s(86), 0))
}

// stripSong is the strip's picture and words: a tap there brings the full page back.
func (r *renderer) stripSong(library bool) image.Rectangle {
	b := r.stripRect()
	back, _, _, _ := r.stripButtons(library)
	return image.Rect(b.Min.X, b.Min.Y, back.Min.X-r.s(8), b.Max.Y)
}

// musicStrip draws the strip over whatever the clock page has under it.
func (r *renderer) musicStrip(s scene) {
	rd := s.radio
	b := r.stripRect()
	r.footControls(b.Min.Y - r.s(8))
	rad := float64(r.s(16))
	r.roundFill(b, rad, shift(walnut, 6), shift(walnut, 2))
	r.roundStroke(b, rad, 2, ember)

	// The picture: the song's cover or the station's logo when there is one, notes when not.
	pad := r.s(12)
	art := image.Rect(b.Min.X+pad, b.Min.Y+pad, b.Min.X+pad+b.Dy()-2*pad, b.Max.Y-pad)
	r.roundFill(art, float64(r.s(8)), shift(walnut, 18), shift(walnut, 14))
	if pic := stripPicture(rd); pic != nil {
		xdraw.ApproxBiLinear.Scale(r.dst, art.Inset(r.s(2)), pic, pic.Bounds(), draw.Over, nil)
	} else {
		note := "♪"
		r.text(r.title, note, art.Min.X+(art.Dx()-r.width(r.title, note))/2, art.Max.Y-r.s(16), amber)
	}

	// Two lines: who plays and the song ("Artist – Song"), then from where. Paused says so in front
	// of the source.
	station := rd.Now
	if station == "" {
		station = rd.Chosen
	}
	headline, sub := rd.Title, station
	if rd.Artist != "" && rd.Title != "" {
		headline = rd.Artist + " – " + rd.Title
	} else if rd.Artist != "" {
		headline = rd.Artist
	}
	if headline == "" {
		headline, sub = station, ""
	}
	if s.paused {
		sub = joinDot(tr("drawer_paused"), sub)
	}
	back, play, next, closeX := r.stripButtons(s.libraryWord != "")
	tx := art.Max.X + r.s(14)
	room := back.Min.X - r.s(12) - tx
	r.marq.now, r.marq.still = s.now, s.showDrawer || s.appsPop || s.showSheet
	r.marqueeText(r.small, headline, tx, b.Min.Y+r.s(42), room, cream)
	if sub != "" {
		r.marqueeText(r.tiny, sub, tx, b.Min.Y+r.s(76), room, amber)
	}

	// The controls are the buttons the rest of the program draws, icons and all: the strip had a look of
	// its own, the way the Show's square answers did.
	backIcon, nextIcon := skipIcons(s.spoken)
	r.transportButton(back, backIcon, false)
	if s.paused {
		r.transportButton(play, "play", true)
	} else {
		r.transportButton(play, "pause", true)
	}
	r.transportButton(next, nextIcon, false)
	if s.libraryWord != "" {
		r.transportButton(r.stripLibrary(), "bookshelf", false)
	}
	r.transportButton(r.stripVolume(), "volume-high", false)

	// The cross is the icon font's too, so the strip's small way out is drawn the way every other
	// control on the screen is.
	closeCol := r.buttonFace(closeX, float64(closeX.Dx())/2, btnSecondary)
	r.iconIn(closeX, "close", closeIcon, closeCol)
}

// joinDot joins two parts of a line with a dot, leaving out an empty one.
func joinDot(a, b string) string {
	switch {
	case a == "":
		return b
	case b == "":
		return a
	}
	return a + "  ·  " + b
}

// stripPicture is the song's cover, or the station's logo, or nothing.
func stripPicture(rd home.Radio) image.Image {
	if rd.Thumb != nil {
		return rd.Thumb
	}
	if rd.Art != nil {
		return rd.Art
	}
	return nil
}

// clipTo shortens s to fit w with an ellipsis.
func (r *renderer) clipTo(face font.Face, s string, w int) string {
	if r.width(face, s) <= w {
		return s
	}
	return clipRunes(s, 1, func(line string) bool { return r.width(face, line) <= w })
}
