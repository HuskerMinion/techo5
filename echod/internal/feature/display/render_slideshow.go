//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/draw"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// slideshowWash is the theme's ground color, translucent, over a photo — the same technique the
// now-playing screen uses for cover art (render_nowplaying.go's background): the photo stays
// recognizable. Light, because readable.go darkens a bright photo further just where the words go.
const slideshowWash = 90

// slideshowBackground draws a Background-mode photo full-bleed, then the wash over it.
func (r *renderer) slideshowBackground(img *image.RGBA) {
	r.washed.lay(r.dst, img, washOf(walnut, slideshowWash))
}

// artWeather is the rain, snow, storm or fog moving over the weather art, when it is the picture.
func (r *renderer) artWeather(s scene) {
	if s.artFx != fxNone && !s.artFx.calm() {
		r.sky(s.artFx, s.now, r.dst.Rect, image.Rect(r.w/5, 0, r.w*4/5, r.h/2))
		r.artDrawn = true
	}
}

// skyOver lays the weather art's rain or snow over the clock page once the frame is done, in front of
// the panels and the time rather than behind them: the frames that only move the sky (skyAgain) then
// lay it again over the frame kept here, and draw nothing else, where each used to draw the whole page
// again (a Skylight's 1920x1080 took about 380 ms a frame). Only where skyFront says: a frame that
// keeps nothing lets go of the picture it kept, a Skylight's 8 MB, until rain or snow falls again.
func (r *renderer) skyOver(s scene) {
	if !r.skyLast || !skyFront(s) {
		r.skyUnder = nil
		return
	}
	if r.skyUnder == nil || r.skyUnder.Rect != r.dst.Rect {
		r.skyUnder = image.NewRGBA(r.dst.Rect)
	}
	copy(r.skyUnder.Pix, r.dst.Pix)
	r.skyKept = true
	onPhoto(func() { r.artWeather(s) })
}

// skyAgain is a frame that only moves the sky: the frame kept by the last one that drew everything,
// with the rain or snow laid on it at s.now. It says whether it could: false when no frame was kept.
func (r *renderer) skyAgain(s scene) bool {
	if !r.skyKept || r.skyUnder == nil || r.skyUnder.Rect != r.dst.Rect {
		return false
	}
	copy(r.dst.Pix, r.skyUnder.Pix)
	r.artDrawn = false
	onPhoto(func() { r.artWeather(s) })
	return true
}

// skyCovered is something over the clock page that the weather does not fall on: a drawer, sheet or
// card over the clock has none, and that frame moves nothing.
func skyCovered(s scene) bool {
	return s.showDrawer || s.showSheet || s.popup != nil || s.appsPop || s.showWifi || s.bt.Pairing || s.pin.open ||
		s.showNotification || s.showReminder || s.showAnnouncement || s.setupAsking || s.showVolume || s.cue != "" ||
		s.updateActive || s.announceRecording || s.photoHide != nil
}

// skyOnPage is something drawn on the clock page, among its own words, that rain or snow in front of
// the page would land on: an add-on's card, the music strip, the volume slider, the Call button, or a
// call's Hang up and details over the page.
func skyOnPage(s scene) bool {
	return s.addonCard != nil || s.strip || s.volSlider.open || s.callButton || s.callOverPage()
}

// skyFront is the weather art's rain or snow going in front of the clock page (skyOver), the frame
// under it kept for the frames that only move it (skyAgain): only what falls, over a page with nothing
// on it that the weather would cover. A storm's flash and bolt, fog and wind would wash over the digits.
func skyFront(s scene) bool {
	return s.artFx.falls() && !skyCovered(s) && !skyOnPage(s)
}

// skyBehind is the weather art's weather moving under the clock page, drawn with the art as it was
// before rain and snow went in front: a storm, fog or wind, or rain or snow while something is on the
// page. Each of its frames draws the whole page again, so it has no clockFrameKey.
func skyBehind(s scene) bool {
	return s.artFx != fxNone && !s.artFx.calm() && !skyCovered(s) && !skyFront(s)
}

// slideshowScreensaverPage is Screensaver mode: the photo full-bleed, and — unless the overlay is
// off — the wash plus a clock, small (cornerClock) or normal size (the same layout bigClock uses,
// without its weather and timers, which belong to the ordinary idle page).
func (r *renderer) slideshowScreensaverPage(s scene) {
	r.fadeWords(s.photoWordsShort, s.slideshowScreensaver, s.now.Unix(), func(words bool) {
		page := s
		if !words {
			page.slideshowCaptions, page.slideshowCollageTitle = nil, ""
		}
		r.screensaverPhoto(page)
	})
	r.photoCountdown(s)
}

// screensaverPhoto is the screensaver's photo with its words and clock.
func (r *renderer) screensaverPhoto(s scene) {
	if s.slideshowOverlay == config.SlideshowOverlayOff {
		draw.Draw(r.dst, r.dst.Rect, s.slideshowScreensaver, s.slideshowScreensaver.Bounds().Min, draw.Src)
		r.artWeather(s)
		r.collageTitleStrip(s)
		if len(s.slideshowCaptions) > 0 {
			// No wash with no clock, and none for the words alone: readable.go darkens just under them.
			r.readableOver(s.slideshowScreensaver, walnut, 0, func() { r.photoCaptions(s.slideshowCaptions, false) })
		}
		return
	}
	// Washed as the background is, and kept for the second when it is the weather art (washedArt).
	r.washed.lay(r.dst, s.slideshowScreensaver, washOf(walnut, slideshowWash))
	r.artWeather(s)
	r.collageTitleStrip(s)
	r.readableOver(s.slideshowScreensaver, walnut, slideshowWash, func() {
		// The date and place on the side the clock is not: the foot unless the clock is there (#573).
		at := s.slideshowClockAt
		r.photoCaptions(s.slideshowCaptions, at == config.SlideshowAtBottom)
		switch s.slideshowOverlay {
		case config.SlideshowOverlaySmall:
			// The time's line: at the top as it was, across the middle, or along the foot.
			y := r.margin + r.s(26)
			switch at {
			case config.SlideshowAtCenter:
				y = r.h/2 + r.s(10)
			case config.SlideshowAtBottom:
				y = r.h - r.margin
			}
			r.cornerClockAt(s, y)
			if s.saverWeather {
				// On the corner clock's line, just before it.
				t := clockText(s.now)
				r.saverWeather(s.weather, r.w-r.margin-r.width(r.small, t)-r.s(24), y, 1)
			}
		case config.SlideshowOverlayMedium:
			// The compact clock the corner styles use, at the right: the time at the size of the
			// weather's reading, the date under it, readable across a room and off the middle of the photo.
			// Its block runs from the time's baseline to the date's, or the weather's under it.
			below := r.s(48) // the date's baseline under the time's
			if s.saverWeather {
				below = r.s(102) // and the weather's
			}
			base := r.margin + r.s(84)
			switch at {
			case config.SlideshowAtCenter:
				base = r.h/2 - below/2 + r.s(24)
			case config.SlideshowAtBottom:
				base = r.h - r.margin - below
			}
			d := r.timeAndDateAt(s.now, base, "", 1, 0, true, 0)
			if s.saverWeather {
				r.saverWeather(s.weather, r.w-r.margin, d.Max.Y+r.s(44), 1)
			}
		default:
			// Centered across; down the screen it was in the middle, and stays so unless it is asked for
			// the foot. The digits keep the size they have in the middle (roof).
			base, roof := r.h/2+r.s(60), 0
			if at == config.SlideshowAtBottom {
				below := r.s(70) // the date's baseline under the time's
				if s.saverWeather {
					below = r.s(130) // and the weather's
				}
				base = r.h - r.margin - below
				roof = base - (r.h/2 + r.s(60))
			}
			d := r.timeAndDateAt(s.now, base, "", 0, 0, false, roof)
			if s.saverWeather {
				r.saverWeather(s.weather, r.w/2, d.Max.Y+r.s(50), 0)
			}
		}
	})
}

// photoCountdown is how much of the screensaver photo's time has gone (#656): a thin line along the
// very foot of the screen, filling from the left until the next photo, over a fainter one the whole
// way across that says where it ends. Both are the words' color, see-through, as faint as a line can
// be and still be seen: the photo shows through, and they dim with the screen as the clock does. A
// faint dark edge along the top of both keeps them seen on a bright photo, where a light line alone
// was lost.
func (r *renderer) photoCountdown(s scene) {
	if !s.saverCountdown {
		return
	}
	top := r.h - max(r.s(countdownThick), 2)
	edge := top - max(r.s(countdownEdge), 1)
	draw.Draw(r.dst, image.Rect(0, edge, r.w, top), image.NewUniform(color.RGBA{A: countdownShade}), image.Point{}, draw.Over)
	draw.Draw(r.dst, image.Rect(0, top, r.w, r.h), image.NewUniform(washOf(cream, countdownTrack)), image.Point{}, draw.Over)
	if done := int(float64(r.w)*min(max(s.saverDone, 0), 1) + 0.5); done > 0 {
		draw.Draw(r.dst, image.Rect(0, top, done, r.h), image.NewUniform(washOf(cream, countdownFill)), image.Point{}, draw.Over)
	}
}

// countdownThick is how thick the countdown's line is, in the Show 5's pixels; countdownTrack and
// countdownFill how opaque its two parts are, out of 255; countdownEdge how far the dark edge under it
// reaches above it, and countdownShade how dark that is.
const (
	countdownThick = 3
	countdownEdge  = 1
	countdownShade = 70
	countdownTrack = 40
	countdownFill  = 110
)

// saverWeather is the weather with the screensaver's clock (#502): the sky's icon and the temperature,
// nothing more, the words' baseline at base. align lines it up on x: -1 starting there, 0 centered on
// it, 1 ending there.
func (r *renderer) saverWeather(w home.Weather, x, base, align int) {
	icon := w.Condition != "" && conditionWords(w.Condition) != ""
	if w.Temp == "" && !icon {
		return
	}
	mark, gap := r.s(weatherMark), r.s(12)
	width := r.width(r.small, w.Temp)
	if icon {
		width += mark
		if w.Temp != "" {
			width += gap
		}
	}
	left := x
	switch align {
	case 0:
		left = x - width/2
	case 1:
		left = x - width
	}
	if icon {
		mid := base - r.s(11)
		r.weatherIcon(w.Condition, left+mark/2, mid, mark)
		r.over.note(image.Rect(left, mid-mark/2, left+mark, mid+mark/2))
		left += mark + gap
	}
	r.text(r.small, w.Temp, left, base, cream)
}

// collageTitleStrip draws the "On this day · 2018 · 2015" bar in the band collageLayout reserved
// along the top edge.
func (r *renderer) collageTitleStrip(s scene) {
	if s.slideshowCollageTitle == "" {
		return
	}
	stripH := max(r.h*9/100, r.s(40))
	draw.Draw(r.dst, image.Rect(0, 0, r.w, stripH), image.NewUniform(color.RGBA{A: 150}), image.Point{}, draw.Over)
	maxW := r.w - 2*r.margin
	// Leave room for a corner clock at the top right when the screensaver puts one there.
	if s.slideshowScreensaver != nil &&
		(s.slideshowOverlay == config.SlideshowOverlaySmall || s.slideshowOverlay == config.SlideshowOverlayMedium) &&
		s.slideshowClockAt == "" {
		maxW = r.w*2/3 - r.margin
	}
	line := r.clipTo(r.tiny, s.slideshowCollageTitle, maxW)
	r.text(r.tiny, line, r.margin, stripH/2+r.s(9), cream)
}

// photoCaptions writes when and where each photo up was taken in its bottom left corner: the place,
// the day under it, and for a memory photo how many years ago it was taken. Each of a pair has its
// own, in its own half. top has them in the top left corner instead, for a clock along the foot (#573).
func (r *renderer) photoCaptions(caps []home.PhotoCaption, top bool) {
	for _, c := range caps {
		x, w := r.margin, r.w-2*r.margin
		if c.Pair {
			w = r.w/2 - 2*r.margin
			if c.Right {
				x += r.w / 2
			}
		}
		if top {
			y := r.margin + r.s(26)
			if c.YearsAgo > 0 {
				r.text(r.tiny, r.clipTo(r.tiny, locale.YearsAgo(screenLang(), c.YearsAgo), w), x, y, cream)
				y += r.s(30)
			}
			if c.Place != "" {
				r.text(r.tiny, r.clipTo(r.tiny, c.Place, w), x, y, cream)
				y += r.s(30)
			}
			if !c.When.IsZero() {
				r.text(r.tiny, r.clipTo(r.tiny, locale.PhotoDate(c.When, screenLang()), w), x, y, cream)
			}
			continue
		}
		y := r.h - r.margin
		if c.YearsAgo > 0 {
			r.text(r.tiny, r.clipTo(r.tiny, locale.YearsAgo(screenLang(), c.YearsAgo), w), x, y, cream)
			y -= r.s(30)
		}
		if !c.When.IsZero() {
			r.text(r.tiny, r.clipTo(r.tiny, locale.PhotoDate(c.When, screenLang()), w), x, y, cream)
			y -= r.s(30)
		}
		if c.Place != "" {
			r.text(r.tiny, r.clipTo(r.tiny, c.Place, w), x, y, cream)
		}
	}
}

// falls is whether fx is rain or snow falling: the weather that goes in front of the clock page over
// the weather art (skyFront).
func (fx skyFx) falls() bool {
	switch fx {
	case fxRain, fxPour, fxSnow, fxSleet, fxHail:
		return true
	}
	return false
}
