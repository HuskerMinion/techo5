//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"math"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// weatherShow is how long the weather page stays after the question that brought it up.
const weatherShow = 30 * time.Second

// weatherRange is today's high and low, in the screen's language. The Spot has drawn these words
// from the catalog for a while; the Show had them hardcoded, which left them English everywhere.
func weatherRange(high, low float64) string {
	return fmt.Sprintf("%s %.0f°   %s %.0f°", tr("weather_high"), high, tr("weather_low"), low)
}

// weatherRain is today's chance of rain, in the screen's language.
func weatherRain(rain int) string {
	return fmt.Sprintf("%s %d%%", tr("weather_rain_probability"), rain)
}

// weatherCacheKey is everything on the weather page that changes only from minute to minute or when
// the theme, forecast or sunrise/sunset tint changes, kept as a comparable struct so cached frames
// allocate nothing.
type weatherCacheKey struct {
	hour, minute int
	clockFmt     int
	weather      home.Weather
	w, h         int
	walnut       color.RGBA
	cream        color.RGBA
	amber        color.RGBA
	dim          color.RGBA
	ember        color.RGBA
	lang         string
	font         string
	fontGen      uint64
	textSize     int
	cond         string
	drifting     bool
	tintColor    color.RGBA
	tintStep     uint8
}

// weatherCloudKey identifies the cached big cloud alpha mask for a panel size and condition.
type weatherCloudKey struct {
	w, h int
	cond string
}

// forecastDaysEqual reports whether two forecast slices draw identically on the weather page.
func forecastDaysEqual(a, b []hass.Day) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if !a[i].When.Equal(b[i].When) || a[i].Condition != b[i].Condition ||
			a[i].High != b[i].High || a[i].Low != b[i].Low || a[i].Rain != b[i].Rain ||
			a[i].HasHigh != b[i].HasHigh || a[i].HasLow != b[i].HasLow || a[i].Night != b[i].Night {
			return false
		}
	}
	return true
}

// dropWeatherCalm releases the drifting-cloud buffers kept while a cloudy weather page is up.
func (r *renderer) dropWeatherCalm() {
	r.weatherBg = nil
	r.weatherSky = nil
	r.weatherTrans = nil
	r.weatherCloud = nil
	r.weatherCloudKey = weatherCloudKey{}
}

// dropWeather releases all kept weather-page buffers when the weather page closes so they do not
// hold several megabytes for the life of the process.
func (r *renderer) dropWeather() {
	r.dropWeatherCalm()
	r.weatherKept = nil
	r.weatherKey = weatherCacheKey{}
	r.weatherDays = nil
}

// weatherPage is today large on the left and the next days as columns on the right.
// weatherPageKept is weatherPage, drawn only when what it shows has changed and copied otherwise: the
// page is most of a frame's cost (its faded icon is a whole panel blended), and a moving sky redraws
// several times a second. When the sky is cloudy with weather animation on, the big cloud behind the
// forecast drifts each frame using the kept background and transmittance with zero allocations.
func (r *renderer) weatherPageKept(s scene) {
	cond := weatherNow(s.weather, s.forecast, s.now)
	drifting := s.sky == fxCloudy
	tintCol, tintW := skySunTint(s.now, s.sunRise, s.sunSet, s.sunOK, s.sunPlaced, s.sky)
	tintStep := uint8(math.Round(tintW * 64))
	key := weatherCacheKey{
		hour: s.now.Hour(), minute: s.now.Minute(), clockFmt: clockIndex(),
		weather: s.weather, w: r.w, h: r.h,
		walnut: walnut, cream: cream, amber: amber, dim: dim, ember: ember,
		lang: screenLang(), font: r.font, fontGen: r.fontGen, textSize: r.textSize,
		cond: cond, drifting: drifting, tintColor: tintCol, tintStep: tintStep,
	}
	ready := len(r.weatherKept) == len(r.dst.Pix) &&
		(!drifting || (len(r.weatherBg) == len(r.dst.Pix) && len(r.weatherSky) == r.h &&
			len(r.weatherTrans) == len(r.dst.Pix)/4 && r.weatherCloud != nil))
	if key == r.weatherKey && forecastDaysEqual(r.weatherDays, s.forecast) && ready {
		copy(r.dst.Pix, r.weatherKept)
		if drifting {
			r.drawDriftingCloud(s.now)
		}
		return
	}
	// Kept with no finger on it, or a press on its button would stay in the copy: the page shows none.
	press := r.press
	r.press.on = false
	if drifting {
		r.buildWeatherDrifting(s, cond, tintCol, float64(tintStep)/64)
	} else {
		r.dropWeatherCalm()
		fillCanvas(r.dst, walnut)
		r.skyTint(r.dst.Rect, tintCol, float64(tintStep)/64)
		r.weatherPage(s)
		r.weatherKept = append(r.weatherKept[:0], r.dst.Pix...)
	}
	r.press = press
	r.weatherKey = key
	r.weatherDays = append(r.weatherDays[:0], s.forecast...)
	if drifting {
		copy(r.dst.Pix, r.weatherKept)
		r.drawDriftingCloud(s.now)
	}
}

// buildWeatherDrifting builds the kept foreground and per-pixel transmittance for a cloudy sky so
// the big background cloud can drift behind the forecast and translucent day boxes each frame.
func (r *renderer) buildWeatherDrifting(s scene, cond string, tintCol color.RGBA, tintW float64) {
	fillCanvas(r.dst, walnut)
	r.skyTint(r.dst.Rect, tintCol, tintW)
	// Keep each row's base sky color before the faded sun or moon is drawn so the drifting cloud
	// hides the sun or moon where it passes in front, matching r.faded(40, weatherIcon).
	if cap(r.weatherSky) < r.h {
		r.weatherSky = make([]color.RGBA, r.h)
	}
	r.weatherSky = r.weatherSky[:r.h]
	for y := range r.h {
		off := r.dst.PixOffset(r.dst.Rect.Min.X, r.dst.Rect.Min.Y+y)
		r.weatherSky[y] = color.RGBA{r.dst.Pix[off], r.dst.Pix[off+1], r.dst.Pix[off+2], 255}
	}
	size := r.w * 3 / 4
	cx, cy := r.w/2, r.h/2+r.s(20)
	switch cond {
	case "partlycloudy":
		r.faded(40, func() { r.sun(cx-size/6, cy-size/6, size/6) })
	case home.PartlyCloudyNight:
		r.faded(40, func() { r.moon(cx-size/6, cy-size/6, size/5) })
	}
	r.weatherBg = append(r.weatherBg[:0], r.dst.Pix...)
	r.weatherForeground(s, cond)
	r.weatherKept = append(r.weatherKept[:0], r.dst.Pix...)

	// Re-render the linear foreground over a green-shifted background to read exact per-pixel
	// transmittance without changing how foreground shapes and shadows blend against walnut.
	for i := 0; i < len(r.dst.Pix); i += 4 {
		g := r.weatherBg[i+1]
		if g < 128 {
			g += 64
		} else {
			g -= 64
		}
		r.dst.Pix[i] = r.weatherBg[i]
		r.dst.Pix[i+1] = g
		r.dst.Pix[i+2] = r.weatherBg[i+2]
		r.dst.Pix[i+3] = 255
	}
	r.weatherForeground(s, cond)

	nPix := len(r.dst.Pix) / 4
	if cap(r.weatherTrans) < nPix {
		r.weatherTrans = make([]uint8, nPix)
	}
	r.weatherTrans = r.weatherTrans[:nPix]
	for p, i := 0, 0; p < nPix; p, i = p+1, i+4 {
		d := int(r.dst.Pix[i+1]) - int(r.weatherKept[i+1])
		if d < 0 {
			d = -d
		}
		t := (d*255 + 32) / 64
		if t > 255 {
			t = 255
		}
		r.weatherTrans[p] = uint8(t)
	}
	r.ensureWeatherCloud(cond)
}

// ensureWeatherCloud renders the big background cloud mask once per panel size and condition so
// cloudy frames can shift and composite it behind the forecast without allocating.
func (r *renderer) ensureWeatherCloud(cond string) {
	k := weatherCloudKey{w: r.w, h: r.h, cond: cond}
	if r.weatherCloud != nil && r.weatherCloudKey == k {
		return
	}
	size := r.w * 3 / 4
	cx, cy := r.w/2, r.h/2+r.s(20)
	cloudX, cloudW := cx, size
	if cond == "partlycloudy" || cond == home.PartlyCloudyNight {
		cloudX, cloudW = cx+size/12, size*3/4
	}
	layer := image.NewRGBA(r.dst.Rect)
	real := r.dst
	r.dst = layer
	r.cloud(cloudX, cy+size/4, cloudW, color.RGBA{255, 255, 255, 255})
	r.dst = real

	minX, minY := layer.Rect.Max.X, layer.Rect.Max.Y
	maxX, maxY := layer.Rect.Min.X, layer.Rect.Min.Y
	for y := layer.Rect.Min.Y; y < layer.Rect.Max.Y; y++ {
		off := layer.PixOffset(layer.Rect.Min.X, y)
		for x := layer.Rect.Min.X; x < layer.Rect.Max.X; x++ {
			if layer.Pix[off+3] != 0 {
				minX, minY = min(minX, x), min(minY, y)
				maxX, maxY = max(maxX, x+1), max(maxY, y+1)
			}
			off += 4
		}
	}
	if minX >= maxX || minY >= maxY {
		r.weatherCloud = image.NewAlpha(image.Rectangle{})
		r.weatherCloudKey = k
		return
	}
	bounds := image.Rect(minX, minY, maxX, maxY)
	m := image.NewAlpha(bounds)
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		sOff := layer.PixOffset(bounds.Min.X, y)
		dOff := m.PixOffset(bounds.Min.X, y)
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			m.Pix[dOff] = layer.Pix[sOff+3]
			sOff += 4
			dOff++
		}
	}
	r.weatherCloud = m
	r.weatherCloudKey = k
}

// drawDriftingCloud composites the cached big cloud at its time-based drift offset behind the
// kept forecast using weatherTrans, with zero allocations. Where the cloud passes over a partly
// cloudy sun or moon, it replaces the faded body with the faded cloud over the base sky row rather
// than blending through it.
func (r *renderer) drawDriftingCloud(now time.Time) {
	m := r.weatherCloud
	if m == nil || m.Rect.Empty() {
		return
	}
	dx := cloudDrift(float64(now.UnixMilli())/1000, r.w)
	ink := cloudInk()
	cr, cg, cb := int(ink.R), int(ink.G), int(ink.B)
	dstRect := r.dst.Rect
	minY := max(m.Rect.Min.Y, dstRect.Min.Y)
	maxY := min(m.Rect.Max.Y, dstRect.Max.Y)
	minX := max(m.Rect.Min.X+dx, dstRect.Min.X)
	maxX := min(m.Rect.Max.X+dx, dstRect.Max.X)
	if minX >= maxX || minY >= maxY {
		return
	}
	pix := r.dst.Pix
	bg := r.weatherBg
	skyRows := r.weatherSky
	trans := r.weatherTrans
	w := dstRect.Dx()
	const cloudAlpha = 40
	for y := minY; y < maxY; y++ {
		sky := skyRows[y-dstRect.Min.Y]
		cR := int(sky.R) + roundDiv255((cr-int(sky.R))*cloudAlpha)
		cG := int(sky.G) + roundDiv255((cg-int(sky.G))*cloudAlpha)
		cB := int(sky.B) + roundDiv255((cb-int(sky.B))*cloudAlpha)
		mOff := m.PixOffset(minX-dx, y)
		dOff := r.dst.PixOffset(minX, y)
		tOff := (y-dstRect.Min.Y)*w + (minX - dstRect.Min.X)
		for x := minX; x < maxX; x++ {
			if ma := int(m.Pix[mOff]); ma != 0 {
				if t := int(trans[tOff]); t != 0 {
					if wt := (ma*t + 127) / 255; wt != 0 {
						pix[dOff] = clampByte(int(pix[dOff]) + roundDiv255((cR-int(bg[dOff]))*wt))
						pix[dOff+1] = clampByte(int(pix[dOff+1]) + roundDiv255((cG-int(bg[dOff+1]))*wt))
						pix[dOff+2] = clampByte(int(pix[dOff+2]) + roundDiv255((cB-int(bg[dOff+2]))*wt))
					}
				}
			}
			mOff++
			dOff += 4
			tOff++
		}
	}
}

func clampByte(v int) uint8 {
	if v < 0 {
		return 0
	}
	if v > 255 {
		return 255
	}
	return uint8(v)
}

func roundDiv255(n int) int {
	if n >= 0 {
		return (n + 127) / 255
	}
	return (n - 127) / 255
}

// weatherSpots is where the weather page puts today: the icon's middle and size, the reading's
// baseline, and the baselines of the condition, the day's range and its rain. The page is composed
// for the Show 5's shape; a panel taller for its width (the Show 8, the Skylight) gives a quarter of
// what it has over to the room above and half to the room inside the page, so its lower half is not
// left empty under a page drawn at the top. Today's lines keep together, in the middle of the boxes'
// height; the boxes stretch, their figures moving down to the foot.
type weatherSpots struct {
	icon            image.Point
	iconSize        int
	reading         image.Point
	cond, rng, rain int
	boxTop, boxFoot int
	name, dayIcon   int
	dayIconSize     int
	high, low, perc int
}

// weatherLayout is the page's spots on this panel; colW is a forecast column's width, which bounds
// its icon.
func (r *renderer) weatherLayout(colW int) weatherSpots {
	down := r.tallerBy() / 4
	grow := r.tallerBy() / 2
	// The lines under one another are a line of their words apart, so larger words keep them apart.
	g := func(px int) int { return r.grownForText(r.s(px)) }
	at := weatherSpots{
		// At 150 across on 190 a storm's bolt hung to within a pixel or two of the condition under it
		// and its rain reached for the reading: a little smaller and higher, it clears both.
		icon:     image.Pt(r.margin+r.s(80), down+r.s(176)+grow/2),
		iconSize: r.s(128),
		reading:  image.Pt(r.margin+r.s(170), down+r.s(225)+grow/2),
		cond:     down + r.s(326) + grow/2,

		boxTop:      down + r.s(88),
		dayIcon:     down + r.s(178) + grow/2,
		dayIconSize: min(colW-r.s(10), r.s(68)+grow/2),
		high:        down + r.s(262) + grow,
	}
	at.rng = at.cond + g(41)
	at.rain = at.rng + g(37)
	at.name = at.boxTop + g(34)
	at.low = at.high + g(38)
	at.perc = at.low + g(38)
	at.boxFoot = at.perc + g(22)
	// Larger words make the boxes taller: they stop short of the Radar button, their figures moving up.
	if over := at.boxFoot - (r.weatherButton().Min.Y - r.s(10)); over > 0 {
		at.dayIcon -= over / 2
		at.high, at.low, at.perc, at.boxFoot = at.high-over, at.low-over, at.perc-over, at.boxFoot-over
	}
	return at
}

func (r *renderer) weatherPage(s scene) {
	r.cornerClock(s)
	r.text(r.small, tr("weather"), r.margin, r.margin+r.s(26), amber)

	cond := weatherNow(s.weather, s.forecast, s.now)
	// The day's weather, large and faint, behind everything.
	// Sized from the width, not the height: on the Show 5 both give 720, but a taller panel would
	// grow this until it swallowed the page.
	if cond != "" && conditionWords(cond) != "" {
		r.faded(40, func() { r.weatherIcon(cond, r.w/2, r.h/2+r.s(20), r.w*3/4) })
	}
	r.weatherBody(s, cond)
}

// weatherForeground draws the corner clock, title and forecast over a prepared cloudy background.
func (r *renderer) weatherForeground(s scene, cond string) {
	r.cornerClock(s)
	r.text(r.small, tr("weather"), r.margin, r.margin+r.s(26), amber)
	r.weatherBody(s, cond)
}

// weatherBody draws today's reading, the five-day columns and the Radar toggle.
func (r *renderer) weatherBody(s scene, cond string) {
	days := s.forecast
	now := s.weather

	left := r.w/2 + r.s(10)
	cols := max(min(5, len(days)-1), 1)
	colW := (r.w - r.margin - left) / cols
	at := r.weatherLayout(colW)

	// Today: a big icon, the reading beside it, the day's range and rain beneath.
	hasIcon := cond != "" && conditionWords(cond) != ""
	if hasIcon {
		r.weatherIcon(cond, at.icon.X, at.icon.Y, at.iconSize)
	}
	big := now.Temp
	if big == "" && len(days) > 0 {
		big = fmt.Sprintf("%.0f°", days[0].High)
	}
	readingX := at.reading.X
	if !hasIcon {
		readingX = r.margin
	}
	r.text(r.big, big, readingX, at.reading.Y, cream)
	// The condition in the sun's pale gold, which a light theme's ground all but swallows: a deeper
	// gold there.
	words := sunPale
	if !dark() {
		words = sunDeep
	}
	r.text(r.body, conditionWords(cond), r.margin, at.cond, words)
	if len(days) > 0 {
		r.text(r.small, weatherRange(days[0].High, days[0].Low), r.margin, at.rng, dim)
		if days[0].Rain >= 0 {
			r.text(r.small, weatherRain(days[0].Rain), r.margin, at.rain, rainInk())
		}
	}

	// The next five days as columns, each with its own icon.
	if len(days) > 1 {
		for i := 0; i < cols; i++ {
			d := days[i+1]
			x := left + i*colW
			// Each day in a filled box with rounded corners, as every other box on the screen is: these
			// were outlines in the rules' color, 1.2:1 on the ground and square, the one page that drew so.
			r.cardRect(image.Rect(x+r.s(3), at.boxTop, x+colW-r.s(3), at.boxFoot), r.s(12), calWash(12))
			name := locale.ShortWeekday(d.When, screenLang())
			if d.When.IsZero() {
				name = fmt.Sprintf("+%d", i+1)
			}
			// The day's name in the quieter ink: the high under it is what the column is for, and in the
			// accent the five names were the loudest thing on the page.
			// Each in the next face down where its own is wider than the column: at 150% on the Skylight
			// the names and the figures ran into the next day's.
			fit := func(f, smaller font.Face, t string) font.Face {
				if r.width(f, t) > colW-r.s(10) {
					return smaller
				}
				return f
			}
			hi := fmt.Sprintf("%.0f°", d.High)
			lo := fmt.Sprintf("%.0f°", d.Low)
			nf, hf, lf := fit(r.small, r.tiny, name), fit(r.body, r.small, hi), fit(r.small, r.tiny, lo)
			r.text(nf, name, x+(colW-r.width(nf, name))/2, at.name, dim)
			r.weatherIcon(d.Condition, x+colW/2, at.dayIcon, at.dayIconSize)
			r.text(hf, hi, x+(colW-r.width(hf, hi))/2, at.high, cream)
			r.text(lf, lo, x+(colW-r.width(lf, lo))/2, at.low, dim)
			if d.Rain > 0 {
				p := fmt.Sprintf("%d%%", d.Rain)
				pf := fit(r.tiny, r.micro, p)
				r.text(pf, p, x+(colW-r.width(pf, p))/2, at.perc, rainInk())
			}
		}
	} else if len(days) == 0 {
		// Wrapped to the room right of today: in one line it ran off the panel's edge.
		msg := tr("ui_weather_no_forecast")
		x := r.w/2 - r.s(20)
		for i, line := range r.wrap(r.tiny, msg, r.w-r.margin-x) {
			r.text(r.tiny, line, x, at.boxTop+r.s(112)+i*r.s(32), dim)
		}
	}
	r.weatherToggle(tr("ui_radar"))
}

// forecastDays is a type alias for the scene.
type forecastDays = []hass.Day

// radarStep is how long each frame of the rain map's loop shows; the newest holds for three.
const radarStep = 600 * time.Millisecond

// weatherButton is the button at the foot of the weather page that turns between the forecast and
// the rain map.
func (r *renderer) weatherButton() image.Rectangle {
	return image.Rect(r.w-r.margin-r.s(150), r.h-r.s(100), r.w-r.margin, r.h-r.s(52))
}

// weatherToggle is that button drawn, with its label centered in it. The box is scaled along with the
// type: it used to be a fixed 150 wide, so on a Show 8 the label grew and the box did not, and
// "Forecast" ran out of both ends of it.
func (r *renderer) weatherToggle(label string) {
	b := r.weatherButton()
	// The same button as everywhere else, labeled in the sheet's own face: this was a beveled box of
	// this page's own, which is what made one program's buttons look like two.
	col := r.buttonFace(b, float64(b.Dy())/2, btnSecondary)
	face := r.faces().button
	r.text(face, label, b.Min.X+(b.Dx()-r.width(face, label))/2, b.Min.Y+b.Dy()/2+r.s(8), col)
}

// radarPage is the rain map filling the panel, the loop's time and the credits over it, and home
// marked in the middle.
func (r *renderer) radarPage(s scene) {
	v := s.radar
	fillCanvas(r.dst, walnut)
	if len(v.Frames) == 0 {
		r.text(r.small, tr("ui_radar"), r.margin, r.margin+r.s(26), amber)
		msg := tr("loading_the_rain_map")
		if !v.Loading && v.Problem != "" {
			msg = tr("no_rain_map") + v.Problem
		}
		for i, line := range r.wrap(r.body, msg, r.w-2*r.margin) {
			r.text(r.body, line, r.margin, r.s(200)+i*r.s(44), dim)
		}
		r.weatherToggle(tr("ui_forecast"))
		return
	}

	// The loop: each past frame for a step, the newest for three.
	n := len(v.Frames)
	cycle := int64(n+2) * radarStep.Milliseconds()
	i := int(s.now.UnixMilli() % cycle / radarStep.Milliseconds())
	if i >= n {
		i = n - 1
	}
	f := v.Frames[i]
	if f.Image.Rect.Size() == r.dst.Rect.Size() {
		draw.Draw(r.dst, r.dst.Bounds(), f.Image, image.Point{}, draw.Src)
	} else {
		// Made before a panel's screen said its size, and about to be made again at it: scaled for now
		// rather than filling a corner.
		xdraw.ApproxBiLinear.Scale(r.dst, r.dst.Rect, f.Image, cover(f.Image.Rect, r.dst.Rect), draw.Src, nil)
	}

	// The weather alerts' shapes, under everything written over the map.
	alertShapes(r.dst, v, s.alerts.Near, image.Point{}, 1, nil, &r.shapes)
	pillY := r.margin + r.s(42) + r.s(10)
	pills, _, _ := r.alertPills(s.alerts.Here, r.margin, pillY)

	// Home: a ring in the accent with a dark edge, readable over rain and map alike.
	h := v.Home
	r.ring(h, r.s(9), walnut)
	r.ring(h, r.s(7), amber)
	r.ring(h, r.s(5), amber)

	// The towns, where there is room: clear of the bands, the Forecast button and the home marker.
	keep := []image.Rectangle{
		image.Rect(0, 0, r.w, r.margin+r.s(42)),
		image.Rect(0, r.h-r.s(34), r.w, r.h),
		image.Rect(r.w-r.s(200), r.h-r.s(110), r.w, r.h),
		image.Rect(h.X-r.s(12), h.Y-r.s(12), h.X+r.s(12), h.Y+r.s(12)),
	}
	keep = append(keep, pills...)
	if v.Note != "" {
		// The note's line over the credits, as wide as the note draws.
		room := r.weatherButton().Min.X - r.s(12) - r.margin
		keep = append(keep, image.Rect(0, r.h-r.s(62), r.margin+r.width(r.tiny, clipText(r, r.tiny, v.Note, room))+r.s(10), r.h-r.s(34)))
	}
	drawPlaces(r.dst, r.tiny, v.Places, keep, func(b image.Rectangle) bool { return b.In(r.dst.Bounds()) }, 14)

	// The time of the frame, and the clock, on dark bands so they read over the map.
	shade := func(rect image.Rectangle) {
		washOver(r.dst, rect, color.RGBA{0, 0, 0, 150})
	}
	label := tr("ui_radar") + "  " + clockText(f.At.Local())
	if i == n-1 {
		label += "  (" + tr("ui_radar_latest") + ")"
	}
	shade(image.Rect(0, 0, r.w, r.margin+r.s(42)))
	r.text(r.small, label, r.margin, r.margin+r.s(26), amber)
	r.cornerClock(s)
	r.drawAlertPills(s.alerts.Here, r.margin, pillY)

	credit := clipText(r, r.tiny, v.Credit, r.w-2*r.margin)
	shade(image.Rect(0, r.h-r.s(34), r.w, r.h))
	r.text(r.tiny, credit, r.margin, r.h-r.s(10), dim)
	if v.Note != "" {
		// Why the source is not the one chosen: a line of its own over the credits, clear of the button.
		room := r.weatherButton().Min.X - r.s(12) - r.margin
		note := clipText(r, r.tiny, v.Note, room)
		shade(image.Rect(0, r.h-r.s(62), r.margin+r.width(r.tiny, note)+r.s(10), r.h-r.s(34)))
		r.text(r.tiny, note, r.margin, r.h-r.s(40), amber)
	}
	r.weatherToggle(tr("ui_forecast"))
}

// ring is a circle outline one pixel wide.
func (r *renderer) ring(c image.Point, radius int, col color.RGBA) {
	for a := 0; a < 360; a += 2 {
		rad := float64(a) * math.Pi / 180
		x := c.X + int(math.Round(float64(radius)*math.Cos(rad)))
		y := c.Y + int(math.Round(float64(radius)*math.Sin(rad)))
		r.dst.SetRGBA(x, y, col)
	}
}
