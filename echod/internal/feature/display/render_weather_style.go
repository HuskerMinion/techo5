//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

// weatherStyle is the clock read from across the room (#813): the time with a large bold day and date on
// the left three fifths, and on the right two fifths the current reading at the top, a larger icon with
// wrapped sky words beside it, and translated Max / Min labels over large next-24-hour high and low numbers
// at the foot. Over weather art or a photo the panels stay light and see-through; with no weather at all
// the time and date take the whole width.
func (r *renderer) weatherStyle(s scene, box image.Rectangle) {
	if box.Dx() <= 0 || box.Dy() <= 0 {
		return
	}
	ink := lerp(walnut, cream, 0.07)
	if s.slideshow != nil {
		ink = color.RGBA{0, 0, 0, 60}
	}
	// The weather corner is not drawn, so the panels reach up into its row; the badges' row stays clear.
	box.Min.Y -= r.s(24)
	// And when nothing takes the foot of the screen, reach down into the empty footer band too.
	if !footerBusy(s) && !s.callButton && !r.cardUp && !timersAtFoot(s) && !s.strip && !glanceShows(s, false) && s.nextUp == nil {
		box.Max.Y += r.s(22)
	}
	gap, rad := r.s(16), r.s(22)
	// The panels sit on the backdrop (the weather art, a photo, the skin's picture): frosted, they show
	// it blurred.
	r.frostBegin()
	defer r.frostEnd()
	left := box
	if w := s.weather; w.Temp != "" || conditionWords(w.Condition) != "" {
		right := image.Rect(box.Max.X-box.Dx()*2/5+gap/2, box.Min.Y, box.Max.X, box.Max.Y)
		left.Max.X = right.Min.X - gap
		r.cardRect(right, rad, ink)
		r.weatherPanel(s, right.Inset(min(r.s(18), right.Dy()/6)))
		r.setWeatherAt(right)
	}
	r.cardRect(left, rad, ink)
	in := left.Inset(min(r.s(22), left.Dy()/6))
	if in.Dx() <= 0 || in.Dy() <= 0 {
		return
	}

	// The date on two lines, the day over the day of the month, both bold in one face that fits them.
	day, date := locale.Weekday(s.now, screenLang()), locale.MonthDay(s.now, screenLang())+alarmSuffix(s)
	dfPx := r.fitPx(true, 64, day, in.Dx())
	if px := r.fitPx(true, 64, date, in.Dx()); px < dfPx {
		dfPx = px
	}
	df := r.pxFace(true, dfPx)
	clockGap := min(r.s(24), max(in.Dy()/8, 4))
	lh := capHeight(df) * 15 / 10
	under := lh + capHeight(df) + df.Metrics().Descent.Ceil() + clockGap
	if maxUnder := in.Dy() * 55 / 100; under > maxUnder && under > 0 {
		dfPx = max(dfPx*maxUnder/under/4*4, 8)
		df = r.pxFace(true, dfPx)
		lh = capHeight(df) * 15 / 10
		clockGap = min(clockGap, max(maxUnder-(lh+capHeight(df)+df.Metrics().Descent.Ceil()), 2))
		under = lh + capHeight(df) + df.Metrics().Descent.Ceil() + clockGap
	}

	hm, ampm := clockHM(s.now), clockSuffix(s.now)
	apFace := r.ampm
	aw := 0
	if ampm != "" {
		if avail := max(in.Dy()-under, 8); capHeight(apFace) > avail/2 {
			apFace = r.pxFace(false, max(avail/2, 8))
		}
		aw = r.width(apFace, ampm) + r.s(14)
	}
	ref := r.atTextSize(r.s(400)) / 4 * 4
	f := r.pxFace(true, ref)
	k := math.Min(
		float64(max(in.Dx()-aw, 8))*0.97/float64(max(r.width(f, hm), 1)),
		float64(max(in.Dy()-under, 8))*0.95/float64(max(capHeight(f), 1)),
	)
	f = r.pxFace(true, max(int(float64(ref)*k), 8))
	w, h := r.width(f, hm), capHeight(f)
	top := in.Min.Y + max(in.Dy()-h-under, 0)/2
	x := in.Min.X + (in.Dx()-w-aw)/2
	r.text(f, hm, x, top+h, cream)
	if ampm != "" {
		r.text(apFace, ampm, x+w+r.s(14), top+capHeight(apFace), r.ampmInk())
	}
	y := top + h + clockGap + capHeight(df)
	cx := in.Min.X + in.Dx()/2
	dayFit := r.clipTo(df, day, in.Dx())
	dateFit := r.clipTo(df, date, in.Dx())
	r.text(df, dayFit, cx-r.width(df, dayFit)/2, y, dateColor(amber))
	r.text(df, dateFit, cx-r.width(df, dateFit)/2, y+lh, dateColor(amber))
	// The whole panel opens the calendar, as the date does under the classic face.
	r.setDateAt(left)
}

// weatherPanel draws the right two fifths: the current reading large at the top, the sky icon with up to
// two lines of condition words beside it, and Max / Min labels over large high and low numbers at the foot.
func (r *renderer) weatherPanel(s scene, wi image.Rectangle) {
	if wi.Dx() <= 0 || wi.Dy() <= 0 {
		return
	}
	wx := s.weather
	sky := conditionWords(wx.Condition)
	hasTemp := wx.Temp != ""
	hasIcon := wx.Condition != ""
	hasSkyRow := hasIcon || sky != ""
	high, low, hasHiLo := weatherRange24(s)

	cx := wi.Min.X + wi.Dx()/2
	tfPx := r.fitPx(true, 150, wx.Temp, wi.Dx()*9/10)
	baseIcon := wi.Dy() * 26 / 100
	iconXPad := 0
	if !hasIcon {
		baseIcon = 0
	} else {
		iconXPad = r.s(4)
	}
	iconGap := 0
	if hasIcon && sky != "" {
		iconGap = r.s(14)
	}
	tw := max(wi.Dx()-iconXPad-baseIcon-iconGap, 8)
	lines := twoLines(r, sky, tw, 34)
	skyRef := r.pxFace(false, r.atTextSize(r.s(34))/4*4)
	cfPx := r.fitPx(false, 34, widest(r, skyRef, lines), tw)

	maxLab, minLab := tr("weather_max"), tr("weather_min")
	hiStr := fmt.Sprintf("%.0f°", math.Round(high)+0)
	loStr := fmt.Sprintf("%.0f°", math.Round(low)+0)
	colW := max(wi.Dx()/2-r.s(10), 8)
	labPx := min(r.fitPx(false, 26, maxLab, colW), r.fitPx(false, 26, minLab, colW))
	numPx := min(r.fitPx(true, 92, hiStr, colW), r.fitPx(true, 92, loStr, colW))

	build := func(scale float64) (tf, cf, labF, numF font.Face, rowIcon, lineH, skyH, secGap, hlGap, total int) {
		tf = r.pxFace(true, max(int(float64(tfPx)*scale)/4*4, 8))
		cfSz := max(int(float64(cfPx)*scale)/4*4, 8)
		cf = r.pxFace(false, cfSz)
		labF = r.pxFace(false, max(int(float64(labPx)*scale)/4*4, 8))
		numF = r.pxFace(true, max(int(float64(numPx)*scale)/4*4, 8))
		secGap = max(int(float64(r.s(18))*scale), 4)
		hlGap = max(int(float64(r.s(10))*scale), 2)
		lineH = capHeight(cf) * 15 / 10
		if len(lines) > 0 {
			skyH = lineH*(len(lines)-1) + capHeight(cf)
		}
		rowIcon = max(int(float64(baseIcon)*scale), skyH)
		if hasIcon && len(lines) > 0 {
			iconDraw := min(rowIcon, max(wi.Dx()/2, 8))
			lineMaxW := max(wi.Dx()-iconXPad-iconDraw-iconGap, 8)
			wide := widest(r, cf, lines)
			for cfSz > 8 && r.width(cf, wide) > lineMaxW {
				cfSz = max(cfSz-4, 8)
				cf = r.pxFace(false, cfSz)
				lineH = capHeight(cf) * 15 / 10
				skyH = lineH*(len(lines)-1) + capHeight(cf)
				rowIcon = max(int(float64(baseIcon)*scale), skyH)
				iconDraw = min(rowIcon, max(wi.Dx()/2, 8))
				lineMaxW = max(wi.Dx()-iconXPad-iconDraw-iconGap, 8)
			}
		}
		blocks := 0
		if hasTemp {
			total += capHeight(tf)
			blocks++
		}
		if hasSkyRow {
			total += rowIcon
			blocks++
		}
		if hasHiLo {
			total += capHeight(labF) + hlGap + capHeight(numF)
			blocks++
		}
		if blocks > 1 {
			total += (blocks - 1) * secGap
		}
		return
	}

	tf, cf, labF, numF, rowIcon, lineH, skyH, secGap, hlGap, partsH := build(1)
	if partsH > wi.Dy() && partsH > 0 {
		scale := float64(wi.Dy()) / float64(partsH)
		tf, cf, labF, numF, rowIcon, lineH, skyH, secGap, hlGap, partsH = build(scale)
		for step := 0; step < 4 && partsH > wi.Dy() && scale > 0.25; step++ {
			scale *= 0.94
			tf, cf, labF, numF, rowIcon, lineH, skyH, secGap, hlGap, partsH = build(scale)
		}
	}

	y := wi.Min.Y + max(wi.Dy()-partsH, 0)/2
	if hasTemp {
		y += capHeight(tf)
		tempFit := r.clipTo(tf, wx.Temp, wi.Dx())
		r.text(tf, tempFit, cx-r.width(tf, tempFit)/2, y, cream)
		if hasSkyRow || hasHiLo {
			y += secGap
		}
	}
	if hasSkyRow {
		iconDraw := 0
		if hasIcon {
			iconDraw = min(rowIcon, max(wi.Dx()/2, 8))
			ix := cx
			if len(lines) > 0 {
				ix = wi.Min.X + iconXPad + iconDraw/2
			}
			r.weatherIcon(wx.Condition, ix, y+rowIcon/2, iconDraw)
		}
		if len(lines) > 0 {
			tx := wi.Min.X
			lineMaxW := wi.Dx()
			if hasIcon {
				tx = wi.Min.X + iconXPad + iconDraw + iconGap
				lineMaxW = max(wi.Max.X-tx, 8)
			}
			ty := y + (rowIcon-skyH)/2 + capHeight(cf)
			for i, l := range lines {
				fit := r.clipTo(cf, l, lineMaxW)
				lx := tx
				if !hasIcon {
					lx = cx - r.width(cf, fit)/2
				}
				r.text(cf, fit, lx, ty+i*lineH, cream)
			}
		}
		y += rowIcon
		if hasHiLo {
			y += secGap
		}
	}
	if hasHiLo {
		// Thin rules, as in the reporter's mockups: one across the panel between what is above and Max /
		// Min, and one down between the two columns (#813).
		rule := max(r.s(2), 1)
		if hasTemp || hasSkyRow {
			ry := y - secGap/2 - rule/2
			r.fillRect(image.Rect(wi.Min.X+wi.Dx()/20, ry, wi.Max.X-wi.Dx()/20, ry+rule), weatherRuleInk)
		}
		colH := capHeight(labF) + hlGap + capHeight(numF)
		r.fillRect(image.Rect(cx-rule/2, y, cx-rule/2+rule, y+colH+numF.Metrics().Descent.Ceil()/2), weatherRuleInk)

		cols := [2]struct {
			lab, num string
			ink      color.Color
		}{{maxLab, hiStr, weatherMaxInk}, {minLab, loStr, weatherMinInk}}
		for i, c := range cols {
			ccx := wi.Min.X + wi.Dx()/4 + i*wi.Dx()/2
			labFit := r.clipTo(labF, c.lab, colW)
			numFit := r.clipTo(numF, c.num, colW)
			r.text(labF, labFit, ccx-r.width(labF, labFit)/2, y+capHeight(labF), c.ink)
			r.text(numF, numFit, ccx-r.width(numF, numFit)/2, y+capHeight(labF)+hlGap+capHeight(numF), cream)
		}
	}
}

// The Weather style's Max label is warm and its Min label cool, and its rules are a faint cream, so they
// read over the panel on art, a photo or the plain background alike (#813).
var (
	weatherMaxInk  = lerp(amber, cream, 0.2)
	weatherMinInk  = color.RGBA{0x96, 0xc2, 0xf0, 0xff}
	weatherRuleInk = color.NRGBA{0xe8, 0xdc, 0xc8, 0x55}
)

// weatherRange24 returns the high and low temperatures over the rolling next 24 hours when hourly
// forecast entries are available (clamped with the live reading so the current temperature never sits
// outside Max / Min), falling back to today's daily forecast clamped with the live reading (#813).
func weatherRange24(s scene) (high, low float64, ok bool) {
	live, hasLive := parseTempValue(s.weather.Temp)
	if !s.now.IsZero() && len(s.style.hours) > 0 {
		// The entry covering now started within the last hour. Not Truncate(time.Hour): that rounds in
		// UTC, so in a zone half an hour off it dropped the current hour's entry for half of each hour.
		from := s.now.Add(-time.Hour + time.Nanosecond)
		until := s.now.Add(24 * time.Hour)
		for _, h := range s.style.hours {
			if !h.HasHigh || h.When.Before(from) || h.When.After(until) {
				continue
			}
			if !ok {
				high, low, ok = h.High, h.High, true
			} else {
				high = max(high, h.High)
				low = min(low, h.High)
			}
			if h.HasLow {
				low = min(low, h.Low)
			}
		}
	}
	if !ok {
		today, found := todayOf(s.style.days, s)
		if !found || !today.HasHigh || !today.HasLow {
			return 0, 0, false
		}
		high, low, ok = today.High, today.Low, true
	}
	if hasLive {
		high = max(high, live)
		low = min(low, live)
	}
	return high, low, true
}

func parseTempValue(raw string) (float64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	end := 0
	for i, r := range s {
		if (i == 0 && (r == '-' || r == '+')) || unicode.IsDigit(r) || r == '.' {
			end = i + len(string(r))
			continue
		}
		break
	}
	if end == 0 {
		return 0, false
	}
	v, err := strconv.ParseFloat(s[:end], 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, false
	}
	return v, true
}

// fitPx is the pixel size for a style face at size, made smaller until line fits w.
func (r *renderer) fitPx(bold bool, size int, line string, w int) int {
	px := max(r.atTextSize(r.s(size))/4*4, 8)
	if line == "" || w <= 0 {
		return px
	}
	f := r.pxFace(bold, px)
	if tw := r.width(f, line); tw > w && tw > 0 {
		px = max(px*w/tw/4*4, 8)
	}
	for px > 8 && r.width(r.pxFace(bold, px), line) > w {
		px = max(px-4, 8)
	}
	return px
}

// fitFace is a style face at size (styleFace), made smaller until line fits w.
func (r *renderer) fitFace(bold bool, size int, line string, w int) font.Face {
	return r.pxFace(bold, r.fitPx(bold, size, line, w))
}

func widest(r *renderer, f font.Face, ls []string) string {
	var best string
	bestW := -1
	for _, l := range ls {
		if w := r.width(f, l); w > bestW {
			best, bestW = l, w
		}
	}
	return best
}

// twoLines breaks words into at most two visually balanced lines when they do not fit w on one line.
func twoLines(r *renderer, words string, w, size int) []string {
	if words == "" {
		return nil
	}
	f := r.fitFace(false, size, words, 1<<20)
	if r.width(f, words) <= w {
		return []string{words}
	}
	parts := strings.Fields(words)
	if len(parts) <= 1 {
		return []string{words}
	}
	best := []string{words}
	bestW := 1 << 30
	for i := 1; i < len(parts); i++ {
		a, b := strings.Join(parts[:i], " "), strings.Join(parts[i:], " ")
		if m := max(r.width(f, a), r.width(f, b)); m < bestW {
			bestW, best = m, []string{a, b}
		}
	}
	return best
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
