//go:build spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/math/fixed"
)

// The Spot's clock styles other than the classic face (clock_style.go), laid out for the circle. The
// rim stays the status ring - listening, muted, a running timer - except that the Sun style draws the
// day's light on it while there is nothing else to say there. The alert pill stays at the top.

type spotFaceKey struct {
	bold bool
	size int
}

// styleFace is a face at size pixels in the screen font at the text size, kept once made; sizes are
// rounded to a few pixels so a style that fits its words to the circle keeps a handful rather than one
// per pixel. A new font or text size empties the set (useFont).
func (r *roundRenderer) styleFace(bold bool, size int) font.Face {
	px := max(r.atTextSize(size)/2*2, 8)
	k := spotFaceKey{bold, px}
	if f, ok := r.styleFaces[k]; ok {
		return f
	}
	f := fontFace(r.font, bold, float64(px))
	if f == nil {
		return r.small
	}
	if r.styleFaces == nil || len(r.styleFaces) > 24 {
		r.styleFaces = map[spotFaceKey]font.Face{}
	}
	r.styleFaces[k] = f
	return f
}

// fitted is face at size, made smaller until s fits w.
func (r *roundRenderer) fitted(bold bool, size int, s string, w int) font.Face {
	f := r.styleFace(bold, size)
	if tw := r.width(f, s); tw > w {
		f = r.styleFace(bold, size*w/tw)
	}
	return f
}

// styledClockFace is the clock face in a style other than the classic one.
func (r *roundRenderer) styledClockFace(s roundScene, style string) {
	// The alert pill last, over the face; the styles that reach up where it sits have the badge instead.
	if pillCrowded(style) {
		defer r.alertBadge(s.alerts.Here, alertBadgeY)
	} else {
		defer r.alertPill(s.alerts.Here, clockPillY)
	}
	switch style {
	case styleBig:
		r.bigFace(s)
	case styleFlip:
		r.flipFace(s)
	case styleLED:
		r.ledFace(s)
	case styleAnalog:
		r.analogFace(s)
	case styleWords:
		r.wordsFace(s)
	case styleSun:
		r.sunFace(s)
	case styleDashboard:
		r.dashboardFace(s)
	case styleBinary:
		r.binaryFace(s)
	case styleWorld:
		r.worldFace(s)
	case styleAgenda:
		r.agendaFace(s)
	case styleGlow:
		r.glowFace(s)
	case styleNixie:
		r.nixieFace(s)
	case styleStack:
		r.stackFace(s)
	case styleOverlap:
		r.overlapFace(s)
	case styleWeather:
		r.weatherStyleFace(s)
	}
}

// footLine is the one line a style keeps at its foot: a running timer, else a missed alarm, else
// what the style would say there anyway.
func (r *roundRenderer) footLine(s roundScene, baseline int, otherwise string) {
	switch {
	case len(s.timers) > 0:
		r.centered(r.body, tr("timer")+" "+clockDuration(s.timers[0].Left), baseline, colTimer)
	case s.missed != "":
		r.centered(r.small, s.missed, baseline, colTimer)
	case s.slideshowTrouble != "":
		r.centered(r.small, s.slideshowTrouble, baseline, colDim)
	case otherwise != "":
		r.centered(r.small, otherwise, baseline, colDim)
	}
}

// linkWord is what the status word says of a lost Wi-Fi or Home Assistant, as the Show's header does.
func linkWord(down string) string {
	switch down {
	case linkNoWifi:
		return tr("no_wifi")
	case linkNoHome:
		return tr("no_home_assistant")
	case linkPortal:
		return tr("portal_sign_in_needed")
	}
	return ""
}

// statusLineH is the step up from the status word to a second one over it.
const statusLineH = 26

// statusWord is the word a clock face puts over the time: what is true of the device now.
//
// What the device has lost is said here in the timer's amber and never in the mute's red, which with
// the red rim means one thing only. Muted as well, the mute keeps its line and its rim and the loss
// goes on a line of its own over it: neither is a reason to stop saying the other.
func (r *roundRenderer) statusWord(s roundScene, baseline int) {
	lost := linkWord(s.linkDown)
	switch {
	case s.setupAsking:
		r.centered(r.label, tr("a_browser_is_asking"), baseline, colMuted)
	case s.muted && micOffPillShown():
		r.centered(r.label, tr("microphone_off"), baseline, colMuted)
		if lost != "" {
			r.centered(r.label, lost, baseline-statusLineH, colTimer)
		}
	case s.btPairing:
		// Pairing is what a hand at the Spot is doing now, so it keeps the line; a loss goes over it.
		r.centered(r.label, tr("bluetooth_pairing"), baseline, colBluetooth)
		if lost != "" {
			r.centered(r.label, lost, baseline-statusLineH, colTimer)
		}
	case lost != "":
		r.centered(r.label, lost, baseline, colTimer)
	case s.playing:
		r.centered(r.label, tr("ui_playing"), baseline, colDim)
	case s.paused:
		r.centered(r.label, tr("ui_paused"), baseline, colDim)
	}
}

// shortDay is the day and the temperature, for a style's foot: "Wed 16  ·  72°".
func shortDay(s roundScene) string {
	line := locale.DayAndNumber(s.now, screenLang())
	if s.weather.Temp != "" {
		line += "  ·  " + s.weather.Temp
	}
	return line
}

// hourMinute is the time's two halves as the clock format writes them.
func hourMinute(now time.Time) (string, string) {
	hm := strings.SplitN(clockHM(now), ":", 2)
	if len(hm) < 2 {
		return clockHM(now), ""
	}
	return hm[0], hm[1]
}

// bigFace is the hours over the minutes, as large as the circle allows.
func (r *roundRenderer) bigFace(s roundScene) {
	h, m := hourMinute(s.now)
	f := r.styleFace(true, 170)
	r.centered(f, h, 212, colText)
	r.centered(f, m, 398, colAccent)
	if ampm := clockSuffix(s.now); ampm != "" {
		r.line(90, 236, 196, 236, 2, colTrack)
		r.line(284, 236, 390, 236, 2, colTrack)
		r.centered(r.label, ampm, 244, colDim)
	} else {
		r.line(120, 236, 360, 236, 2, colTrack)
	}
	r.footLine(s, 444, shortDay(s))
}

// flipFace is the time on flip cards.
func (r *roundRenderer) flipFace(s roundScene) {
	r.statusWord(s, 118)
	h, m := hourMinute(s.now)
	cards := []string{}
	if len(h) == 2 {
		cards = append(cards, h[:1])
	}
	cards = append(cards, h[len(h)-1:], m[:1], m[1:])
	const cw, ch, gap, apart = 86, 150, 8, 22
	total := len(cards)*cw + (len(cards)-2)*gap + apart
	x, y := center-total/2, 140
	f := r.styleFace(true, 118)
	for i, c := range cards {
		b := image.Rect(x, y, x+cw, y+ch)
		r.roundFill(b, 10, color.RGBA{36, 42, 52, 255}, color.RGBA{28, 33, 41, 255})
		r.cardFigure(f, c, image.Rect(x, y+ch*12/100, x+cw, y+ch-ch*12/100), colText)
		r.line(float64(x), float64(y+ch/2), float64(x+cw), float64(y+ch/2), 3, colBackground)
		x += cw + gap
		if i == len(cards)-3 {
			x += apart - gap
		}
	}
	line := shortDay(s)
	if ampm := clockSuffix(s.now); ampm != "" {
		line = ampm + "  ·  " + line
	}
	r.centered(r.small, line, 330, colDim)
	r.footLine(s, 372, "")
}

// cardFigure draws a flip card's figure in ink, stretched tall and narrow into box, as the night's
// flip clock does. Zero is the face's round O, since its own zero carries a slash.
func (r *roundRenderer) cardFigure(face font.Face, s string, box image.Rectangle, ink color.RGBA) {
	c := []rune(s)[0]
	if c == '0' {
		c = 'O'
	}
	b, _ := font.BoundString(face, string(c))
	gw, gh := (b.Max.X - b.Min.X).Ceil(), (b.Max.Y - b.Min.Y).Ceil()
	if gw <= 0 || gh <= 0 {
		return
	}
	glyph := image.NewRGBA(image.Rect(0, 0, gw, gh))
	(&font.Drawer{Dst: glyph, Src: image.NewUniform(ink), Face: face,
		Dot: fixed.Point26_6{X: -b.Min.X, Y: -b.Min.Y}}).DrawString(string(c))
	h := box.Dy()
	w := min(gw*h/gh*72/100, box.Dx()*80/100)
	if c == '1' {
		w = min(w, box.Dx()*44/100)
	}
	x := box.Min.X + (box.Dx()-w)/2
	xdraw.BiLinear.Scale(r.dst, image.Rect(x, box.Min.Y, x+w, box.Max.Y), glyph, glyph.Bounds(), xdraw.Over, nil)
}

// capHeightOf is how tall face's figures stand above the baseline.
func capHeightOf(face font.Face) int {
	if b, _, ok := face.GlyphBounds('8'); ok {
		return (-b.Min.Y).Ceil()
	}
	return face.Metrics().Ascent.Ceil() * 7 / 10
}

// segmentsLit are the seven segments each digit lights: a top, b top right, c bottom right, d bottom,
// e bottom left, f top left, g middle.
var segmentsLit = [10]string{"abcdef", "bc", "abdeg", "abcdg", "bcfg", "acdfg", "acdefg", "abc", "abcdefg", "abcdfg"}

// ledFace is the time in seven-segment digits, the unlit segments faintly behind.
func (r *roundRenderer) ledFace(s roundScene) {
	r.statusWord(s, 118)
	digits := faceDigits(s.now)
	const dw, dh, t = 40.0, 84.0, 9.0
	gap, colon := dw*0.42, t*2
	ampm := clockSuffix(s.now)
	aw := 0.0
	if ampm != "" {
		aw = float64(r.width(r.label, ampm)) + 8
	}
	total := 4*dw + 3*gap + colon + aw
	x, top := float64(center)-total/2, 184.0
	lit, ghost := colAccent, lerp(colBackground, colAccent, 0.1)
	for i, d := range digits {
		r.segmentDigitAt(x, top, dw, dh, t, d, lit, ghost)
		x += dw + gap
		if i == 1 {
			cx := x - gap/2 + colon/2
			r.discAt(cx, top+dh*0.3, t*0.55, lit)
			r.discAt(cx, top+dh*0.7, t*0.55, lit)
			x += colon
		}
	}
	if ampm != "" {
		r.text(r.label, ampm, int(x-gap+8), int(top+dh), lit)
	}
	r.centered(r.small, locale.LongDate(s.now, screenLang()), 330, colDim)
	r.footLine(s, 372, "")
}

// faceDigits is the time as four digit places, hours then minutes; a 12-hour clock leaves the first
// place empty (-1) before ten.
func faceDigits(now time.Time) [4]int {
	h, m := hourMinute(now)
	digits := [4]int{-1, -1, -1, -1}
	if len(h) == 2 {
		digits[0] = int(h[0] - '0')
	}
	digits[1] = int(h[len(h)-1] - '0')
	if len(m) == 2 {
		digits[2], digits[3] = int(m[0]-'0'), int(m[1]-'0')
	}
	return digits
}

// segmentDigitAt draws one seven-segment digit, w by h at x, top, each segment t thick.
func (r *roundRenderer) segmentDigitAt(x, top, w, h, t float64, digit int, lit, ghost color.RGBA) {
	on := ""
	if digit >= 0 && digit <= 9 {
		on = segmentsLit[digit]
	}
	g := t * 0.9
	mid := top + h/2
	for _, sg := range []struct {
		name           byte
		x0, y0, x1, y1 float64
	}{
		{'a', x + g, top, x + w - g, top},
		{'d', x + g, top + h, x + w - g, top + h},
		{'g', x + g, mid, x + w - g, mid},
		{'f', x, top + g, x, mid - g},
		{'b', x + w, top + g, x + w, mid - g},
		{'e', x, mid + g, x, top + h - g},
		{'c', x + w, mid + g, x + w, top + h - g},
	} {
		c := ghost
		if strings.IndexByte(on, sg.name) >= 0 {
			c = lit
		}
		r.line(sg.x0, sg.y0, sg.x1, sg.y1, t, c)
	}
}

// analogFace is a dial across the whole face, the weather above the middle and the date below it.
func (r *roundRenderer) analogFace(s roundScene) {
	const R = 212.0
	at := func(dist, deg float64) (float64, float64) {
		a := (deg - 90) * math.Pi / 180
		return center + dist*math.Cos(a), center + dist*math.Sin(a)
	}
	for i := range 60 {
		long := i%5 == 0
		in, w, c := R-12, 2.0, color.RGBA{70, 80, 92, 255}
		if long {
			in, w, c = R-26, 4, colText
		}
		x0, y0 := at(R, float64(i*6))
		x1, y1 := at(in, float64(i*6))
		r.line(x0, y0, x1, y1, w, c)
	}
	num := r.styleFace(false, 28)
	for n, deg := range map[string]float64{"12": 0, "3": 90, "6": 180, "9": 270} {
		x, y := at(R-52, deg)
		r.centered2(num, n, int(x), int(y)+capHeightOf(num)/2, colDim)
	}
	if w := s.weather; w.Temp != "" {
		const u = 11.0
		tw := r.width(r.small, w.Temp)
		icon := 0
		if conditionWords(w.Condition) != "" {
			icon = int(2*u) + 8
		}
		left := center - (tw+icon)/2
		if icon > 0 {
			r.weatherIcon(w.Condition, float64(left)+u, 142, u)
		}
		r.text(r.small, w.Temp, left+icon, 150, colText)
	}
	day := upper(locale.DayAndNumber(s.now, screenLang()))
	dw := r.width(r.label, day) + 20
	// The window a shade up from the ground, toward the track's color: on a light skin too.
	window := lerpRGB(colBackground, colTrack, 0.6)
	r.roundFill(image.Rect(center-dw/2, 302, center+dw/2, 334), 8, window, window)
	r.centered(r.label, day, 325, colText)
	r.footLine(s, 362, "")
	hand := func(deg, length, back, w float64, c color.RGBA) {
		x0, y0 := at(-back, deg)
		x1, y1 := at(length, deg)
		r.line(x0, y0, x1, y1, w, c)
	}
	h, m, sec := float64(s.now.Hour()%12), float64(s.now.Minute()), float64(s.now.Second())
	hand((h+m/60)*30, 104, 16, 12, colText)
	hand((m+sec/60)*6, 166, 16, 8, colText)
	hand(sec*6, 178, 28, 3, colAccent)
	r.discAt(center, center, 9, colAccent)
	r.discAt(center, center, 4, colBackground)
	r.over.note(image.Rect(center-int(R), center-int(R), center+int(R), center+int(R)))
}

// wordsFace says the time down the middle of the circle.
func (r *roundRenderer) wordsFace(s roundScene) {
	said := clockWords(s.now)
	lead, hour, period := said.Lead(), said.Hour, said.Period
	number, link := said.Count, said.Link
	if number == "" {
		// "halb sieben": the link stands where the count would.
		number, link = link, ""
	}
	room := func(y int) int { return chord(y) - 60 }
	if said.HourFirst && lead != "" {
		// Spanish reads top to bottom on three lines: "son las / nueve / y tres de la noche", the
		// minutes and the part of the day sharing a line, each shrunk to fit the circle's width;
		// when the pair would come out too small together - "y cuarenta y tres de la madrugada" -
		// the part of the day takes a line of its own.
		if said.Intro != "" {
			r.centered(r.styleFace(false, 28), said.Intro, 110, colDim)
		}
		r.centered(r.fitted(true, 84, hour, room(180)), hour, 180, colAccent)
		if period == "" {
			r.centered(r.fitted(true, 56, lead, room(250)), lead, 250, colText)
		} else if p := r.width(r.styleFace(false, 22), period); p > room(250)/3 && 22*(room(250)/3)/p < 18 {
			r.centered(r.fitted(true, 56, lead, room(245)), lead, 245, colText)
			r.centered(r.fitted(false, 22, period, room(300)), period, 300, colDim)
		} else {
			pf := r.fitted(false, 22, period, room(250)/3)
			lw := room(250) - 14 - r.width(pf, period)
			lf := r.fitted(true, 56, lead, lw)
			lw = r.width(lf, lead)
			x := center - (lw+14+r.width(pf, period))/2
			r.text(lf, lead, x, 250, colText)
			r.text(pf, period, x+lw+14, 250, colDim)
		}
		r.footLine(s, 394, shortDay(s))
		return
	}
	if lead == "" {
		if said.Intro != "" {
			r.centered(r.styleFace(false, 30), said.Intro, 150, colDim)
		}
		r.centered(r.fitted(true, 84, hour, room(236)), hour, 236, colAccent)
		if period != "" {
			r.centered(r.styleFace(false, 22), period, 290, colDim)
		}
		r.footLine(s, 360, shortDay(s))
		return
	}
	r.centered(r.styleFace(false, 28), said.Intro, 110, colDim)
	r.centered(r.fitted(true, 64, number, room(168)), number, 168, colText)
	r.centered(r.styleFace(false, 30), link, 214, colDim)
	r.centered(r.fitted(true, 84, hour, room(298)), hour, 298, colAccent)
	if period != "" {
		r.centered(r.styleFace(false, 22), period, 344, colDim)
	}
	r.footLine(s, 394, shortDay(s))
}

// sunFace is the time over the day's light on the rim (sunRim); until home's place is known, the
// classic face.
func (r *roundRenderer) sunFace(s roundScene) {
	if !s.style.sunOK {
		r.classicClockFace(s)
		return
	}
	r.statusWord(s, 118)
	r.timeLine(s.now, 206)
	r.centered(r.small, locale.LongDate(s.now, screenLang()), 256, colDim)
	line := 298
	if weatherLine(s.weather) != "" {
		r.clockWeather(s.weather, line)
		line += 38
	}
	if len(s.timers) > 0 || s.missed != "" {
		r.footLine(s, line, "")
		line += 34
	}
	warm := color.RGBA{230, 170, 120, 255}
	r.centered(r.tiny, fmt.Sprintf(tr("ui_sunrise_sunset_times"), clockText(s.style.rise), clockText(s.style.set)), line+4, warm)
}

// sunRim is the rim as the whole day: noon at the top, midnight at the bottom, daylight from sunrise
// to sunset in warm colors, and a dot where now is.
func (r *roundRenderer) sunRim(s roundScene) {
	angle := func(t time.Time) float64 {
		h := float64(t.Hour()) + float64(t.Minute())/60
		return math.Mod((h-12)/24*2*math.Pi+4*math.Pi, 2*math.Pi)
	}
	a0, a1 := angle(s.style.rise), angle(s.style.set)
	if a1 < a0 {
		a1 += 2 * math.Pi
	}
	r.sunRing(a0, a1)
	mid := (rimIn + rimOut) / 2.0
	for _, t := range []time.Time{s.style.rise, s.style.set} {
		a := angle(t)
		r.discAt(center+mid*math.Sin(a), center-mid*math.Cos(a), 3, color.RGBA{255, 214, 150, 255})
	}
	a := angle(s.now)
	x, y := center+mid*math.Sin(a), center-mid*math.Cos(a)
	r.discAt(x, y, 12, colBackground)
	r.discAt(x, y, 9, colText)
	for _, h := range []struct {
		label string
		deg   float64
	}{{"12", 0}, {"6", 90}, {"12", 180}, {"6", 270}} {
		a := h.deg * math.Pi / 180
		d := float64(rimIn) - 20
		r.centered2(r.tiny, h.label, int(center+d*math.Sin(a)), int(center-d*math.Cos(a))+6, colDim)
	}
}

// sunRing is the rim in one pass: night blue all round, and daylight from a0 to a1 (radians from the
// top, clockwise; a1 may run past a full turn), warm in the middle of the day and rosier at its ends.
// One pass over the ring rather than an arc per shade, each of which is a pass of its own.
func (r *roundRenderer) sunRing(a0, a1 float64) {
	night := color.RGBA{22, 30, 52, 255}
	noon, edge := color.RGBA{255, 196, 70, 255}, color.RGBA{240, 110, 80, 255}
	cx, cy := float64(center), float64(center)
	r0, r1 := float64(rimIn), float64(rimOut)
	outer, inner := r1+1, r0-1
	b := r.dst.Rect
	span := a1 - a0
	for y := max(int(cy-r1)-1, b.Min.Y); y <= min(int(cy+r1)+1, b.Max.Y-1); y++ {
		dy := float64(y) + 0.5 - cy
		if math.Abs(dy) > outer {
			continue
		}
		xo := math.Sqrt(outer*outer-dy*dy) + 1
		spans := [][2]int{{int(cx - xo), int(cx + xo)}}
		if math.Abs(dy) < inner-1 {
			xi := math.Sqrt(inner*inner-dy*dy) - 1
			spans = [][2]int{{int(cx - xo), int(cx - xi)}, {int(cx+xi) + 1, int(cx + xo)}}
		}
		for _, sp := range spans {
			for x := max(sp[0], b.Min.X); x <= min(sp[1], b.Max.X-1); x++ {
				dx := float64(x) + 0.5 - cx
				d := math.Hypot(dx, dy)
				if d < r0-1 || d > r1+1 {
					continue
				}
				c := night
				rel := math.Mod(math.Atan2(dx, -dy)-a0+4*math.Pi, 2*math.Pi)
				if rel <= span {
					e := math.Abs(rel/span-0.5) * 2
					c = lerp(noon, edge, e*e)
				}
				r.blend(x, y, c, math.Min(math.Min(d-(r0-1), (r1+1)-d), 1))
			}
		}
	}
}

// dashboardFace is the time, the next two events and three days of weather.
func (r *roundRenderer) dashboardFace(s roundScene) {
	h := r.styleFace(true, 76)
	hm := clockHM(s.now)
	ampm := clockSuffix(s.now)
	aw := 0
	if ampm != "" {
		aw = r.width(r.label, ampm) + 6
	}
	x := center - (r.width(h, hm)+aw)/2
	r.text(h, hm, x, 138, colText)
	if ampm != "" {
		r.text(r.label, ampm, x+r.width(h, hm)+6, 138, colText)
	}
	r.centered(r.styleFace(false, 20), locale.LongDate(s.now, screenLang()), 172, colDim)
	r.line(90, 196, 390, 196, 2, colTrack)

	f := r.styleFace(false, 20)
	if len(s.style.next) == 0 {
		r.centered(f, tr("calendar_nothing_coming_up"), 246, colDim)
	}
	for i, e := range s.style.next[:min(len(s.style.next), 2)] {
		y := 232 + i*36
		when := dashWhenSpot(e.Start, e.AllDay, s.now)
		r.text(f, when, 96, y, colTimer)
		tx := r.eventDot(s.style.eventColor(e), 96+100, y, f)
		r.text(f, spotClip(r, f, e.Summary, 392-tx), tx, y, colText)
	}
	r.line(90, 290, 390, 290, 2, colTrack)
	if len(s.timers) > 0 || s.missed != "" {
		r.footLine(s, 336, "")
		return
	}
	days := s.style.days[:min(len(s.style.days), 3)]
	for i, d := range days {
		cx := center - 100 + i*100
		name := locale.ShortWeekday(d.When, screenLang())
		if i == 0 {
			name = tr("today")
		}
		r.centered2(r.styleFace(true, 18), name, cx, 318, colDim)
		r.weatherIcon(d.Condition, float64(cx), 350, 13)
		r.centered2(r.styleFace(false, 22), fmt.Sprintf("%.0f°", d.High), cx, 392, colText)
	}
}

// eventDot draws the dot in an event's calendar color c that the Dashboard and the Agenda put before
// its name, at x on the line whose baseline is y in face, its middle at the middle of the face's capitals,
// and is where the name starts after it. Small beside the name, so the list still reads as names and
// times first.
func (r *roundRenderer) eventDot(c color.RGBA, x, y int, face font.Face) int {
	rad := float64(capHeightOf(face)) * 0.3
	r.discAt(float64(x)+rad, float64(y)-float64(capHeightOf(face))/2, rad, c)
	return x + int(2*rad) + 8
}

// dashWhenSpot is when an event starts, short enough for the circle.
func dashWhenSpot(start time.Time, allDay bool, now time.Time) string {
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	tomorrow := today.AddDate(0, 0, 1)
	switch {
	case !allDay && !start.After(now):
		return tr("ui_running")
	case allDay && start.Before(tomorrow):
		return tr("today")
	case start.Before(tomorrow):
		return clockText(start)
	case start.Before(tomorrow.AddDate(0, 0, 1)):
		return tr("tomorrow")
	}
	return locale.ShortWeekday(start, screenLang())
}

// spotClip is s cut to fit w, with an ellipsis.
func spotClip(r *roundRenderer, f font.Face, s string, w int) string {
	if r.width(f, s) <= w {
		return s
	}
	return clipRunes(s, 0, func(line string) bool { return r.width(f, line) <= w })
}

// weatherStyleFace is the Weather style on the circle (#813): the time large, the date under it, and the
// weather as large as the rest under that, the icon beside the reading and the sky's words below.
func (r *roundRenderer) weatherStyleFace(s roundScene) {
	r.statusWord(s, 118)
	hm := clockHM(s.now)
	r.centered(r.fitted(true, 150, hm, 340), hm, 228, colText)
	date := locale.LongDate(s.now, screenLang())
	r.centered(r.fitted(false, 32, date, 360), date, 274, colDim)
	w := s.weather
	if w.Temp == "" && conditionWords(w.Condition) == "" {
		r.footLine(s, 420, "")
		return
	}
	tf := r.styleFace(true, 64)
	const u = 26.0
	tw := r.width(tf, w.Temp)
	icon := 0
	if conditionWords(w.Condition) != "" {
		icon = int(2*u) + 16
	}
	left := center - (tw+icon)/2
	if icon > 0 {
		r.weatherIcon(w.Condition, float64(left)+u, 330, u)
		r.over.note(image.Rect(left, 330-int(u), left+int(2*u), 330+int(u)))
	}
	r.text(tf, w.Temp, left+icon, 352, colText)
	if sky := conditionWords(w.Condition); sky != "" {
		r.centered(r.fitted(false, 28, sky, 280), sky, 392, colDim)
	}
	r.footLine(s, 432, "")
}
