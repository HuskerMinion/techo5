//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"math"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// weatherStyle is the clock read from across the room (#813): the time very large with the whole date
// large under it on the left two thirds, and on the right third the weather as large, its icon, the
// reading, the sky's words, today's high and low, and the humidity under them. Each half sits
// on a panel, dark and see-through over the weather art or a photo, a shade off the ground without
// one. With no weather at all the time and the date take the whole width.
func (r *renderer) weatherStyle(s scene, box image.Rectangle) {
	ink := lerp(walnut, cream, 0.07)
	if s.slideshow != nil {
		ink = color.RGBA{0, 0, 0, 120}
	}
	// The weather corner is not drawn, so the panels reach up into its row; the badges' row stays clear.
	box.Min.Y -= r.s(24)
	gap, rad := r.s(16), r.s(22)
	left := box
	if w := s.weather; w.Temp != "" || conditionWords(w.Condition) != "" {
		right := image.Rect(box.Max.X-box.Dx()/3+gap/2, box.Min.Y, box.Max.X, box.Max.Y)
		left.Max.X = right.Min.X - gap
		r.roundRect(right, rad, ink)
		r.weatherPanel(s, right.Inset(r.s(18)))
	}
	r.roundRect(left, rad, ink)
	in := left.Inset(r.s(22))

	// The date on two lines, the day over the day of the month, both in one face that fits them.
	day, date := locale.Weekday(s.now, screenLang()), locale.MonthDay(s.now, screenLang())+alarmSuffix(s)
	df := r.fitFace(false, 50, day, in.Dx())
	if f := r.fitFace(false, 50, date, in.Dx()); capHeight(f) < capHeight(df) {
		df = f
	}
	lh := capHeight(df) * 16 / 10
	under := lh + capHeight(df) + df.Metrics().Descent.Ceil() + r.s(28)

	hm, ampm := clockHM(s.now), clockSuffix(s.now)
	aw := 0
	if ampm != "" {
		aw = r.width(r.ampm, ampm) + r.s(14)
	}
	ref := r.atTextSize(r.s(400)) / 4 * 4
	f := r.pxFace(true, ref)
	k := math.Min(float64(in.Dx()-aw)*0.97/float64(r.width(f, hm)), float64(in.Dy()-under)*0.95/float64(capHeight(f)))
	f = r.pxFace(true, int(float64(ref)*k))
	w, h := r.width(f, hm), capHeight(f)
	top := in.Min.Y + (in.Dy()-h-under)/2
	x := in.Min.X + (in.Dx()-w-aw)/2
	r.text(f, hm, x, top+h, cream)
	if ampm != "" {
		r.text(r.ampm, ampm, x+w+r.s(14), top+capHeight(r.ampm), r.ampmInk())
	}
	y := top + h + r.s(28) + capHeight(df)
	cx := in.Min.X + in.Dx()/2
	r.text(df, day, cx-r.width(df, day)/2, y, dateColor(amber))
	date = r.clipTo(df, date, in.Dx())
	r.text(df, date, cx-r.width(df, date)/2, y+lh, dateColor(amber))
	// The whole panel opens the calendar, as the date does under the classic face.
	r.setDateAt(left)
}

// weatherPanel is the right third's weather, from the top of in down: the icon, the reading, the sky's
// words, today's high and low, and the humidity, each line as large as fits the panel's width so the
// whole panel reads from across the room.
func (r *renderer) weatherPanel(s scene, in image.Rectangle) {
	w := s.weather
	sky := conditionWords(w.Condition)
	type detailLine struct {
		text string
		face font.Face
		ink  color.RGBA
	}
	var details []detailLine
	if d, ok := todayOf(s.style.days, s); ok {
		hiLo := highLow(d)
		details = append(details, detailLine{hiLo, r.fitFace(true, 40, hiLo, in.Dx()), cream})
	}
	if w.Humidity != "" {
		hum := tr("weather_humidity") + " " + w.Humidity
		details = append(details, detailLine{hum, r.fitFace(false, 28, hum, in.Dx()), lerp(dim, cream, 0.7)})
	}
	cf := r.fitFace(false, 38, sky, in.Dx())
	ch := capHeight(cf) + cf.Metrics().Descent.Ceil()
	detailsH := 0
	for _, d := range details {
		detailsH += capHeight(d.face) + d.face.Metrics().Descent.Ceil() + r.s(10)
	}
	// The icon gets what the words leave, at most most of the panel's width; while that is under a
	// quarter of the panel's height the reading comes down a size.
	var tf font.Face
	var words, mark int
	for size := 100; ; size -= 12 {
		tf = r.fitFace(true, size, "-88°", in.Dx())
		words = detailsH
		if w.Temp != "" {
			words += capHeight(tf) + r.s(22)
		}
		if sky != "" {
			words += ch + r.s(14)
		}
		mark = min(in.Dx()*6/10, in.Dy()-words-r.s(14))
		if mark >= in.Dy()/4 || size <= 52 {
			break
		}
	}
	if w.Condition == "" || mark < r.s(24) {
		mark = 0
	}
	y := in.Min.Y + (in.Dy()-words-mark-r.s(14)*min(mark, 1))/2
	cx := in.Min.X + in.Dx()/2
	if mark > 0 {
		r.weatherIcon(w.Condition, cx, y+mark/2, mark)
		y += mark + r.s(14)
	}
	if w.Temp != "" {
		y += capHeight(tf)
		r.text(tf, w.Temp, cx-r.width(tf, w.Temp)/2, y, cream)
		y += r.s(22)
	}
	if sky != "" {
		sky = r.clipTo(cf, sky, in.Dx())
		y += capHeight(cf)
		r.text(cf, sky, cx-r.width(cf, sky)/2, y, cream)
		y += ch - capHeight(cf) + r.s(14)
	}
	for _, d := range details {
		txt := r.clipTo(d.face, d.text, in.Dx())
		y += capHeight(d.face) + r.s(10)
		r.text(d.face, txt, cx-r.width(d.face, txt)/2, y, d.ink)
		y += d.face.Metrics().Descent.Ceil()
	}
	r.setWeatherAt(in.Inset(-r.s(18)))
}

// fitFace is a style face at size (styleFace), made smaller until line fits w.
func (r *renderer) fitFace(bold bool, size int, line string, w int) font.Face {
	px := r.atTextSize(r.s(size)) / 4 * 4
	f := r.pxFace(bold, px)
	if tw := r.width(f, line); tw > w && tw > 0 {
		f = r.pxFace(bold, px*w/tw)
	}
	return f
}

// todayOf is today's forecast, the first day of the forecast that is not a night and not already past.
func todayOf(days []hass.Day, s scene) (hass.Day, bool) {
	for _, d := range days {
		if !d.Night && sameDay(d.When.In(s.now.Location()), s.now) {
			return d, true
		}
	}
	return hass.Day{}, false
}
