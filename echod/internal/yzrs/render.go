package yzrs

import (
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"log/slog"
	"strings"
	"sync"
	"time"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed assets/MPLUS1p-Regular.ttf assets/Inter-SemiBold.ttf assets/Inter-Medium.ttf assets/ya-mark-inverse.png assets/yzrs-garbage.json
var assets embed.FS

// 2026-12-21: the MUSE tab and the right-hand timeline rail are retired. Only
// the display changed; every lane (timeline included) is still received,
// validated and stored.
var Modes = [2]string{"CLOCK", "VOICE"}

const (
	ModeClock = iota
	ModeVoice
)

// hudLeft/hudWidth bound the bottom-left Vault status block.
const hudLeft, hudWidth = 36, 176

// Burn-in guard (2026-12-21): nothing is drawn to the right of contentRight.
// From fadeLeft to the edge the finished frame fades to black, and the whole
// picture drifts by up to pixelShiftMax pixels (see Draw).
const (
	contentLeft, contentRight = 48, 872
	contentWidth              = contentRight - contentLeft
	fadeLeft                  = 880
	pixelShiftMax             = 2
)

// CLOCK layout: the clock zone on the left, the garbage panel on the right.
const (
	zoneLeft, zoneRight   = 36, 568
	panelLeft, panelRight = 584, contentRight
)

// clockSize makes the digit glyph about 130px tall (Inter SemiBold "0").
const clockSize = 180

// clockBaseline, dateBaseline and weatherBaseline lay out the CLOCK tab.
const clockBaseline, dateBaseline, weatherBaseline = 226, 280, 332

// markSize is the on-screen size of the small ya mark beside the title.
const markSize = 30

type Renderer struct {
	normal, small, body, large, latin, latinSmall, title font.Face
	kind, row, rowLatin                                  font.Face
	mark                                                 *image.RGBA
	garbage                                              *GarbageCalendar

	// Draw composes on canvas, then copies it shifted onto the target.
	mu     sync.Mutex
	canvas *image.RGBA
}

func NewRenderer() (*Renderer, error) {
	raw, e := assets.ReadFile("assets/MPLUS1p-Regular.ttf")
	if e != nil {
		return nil, e
	}
	f, e := opentype.Parse(raw)
	if e != nil {
		return nil, e
	}
	rawLatin, e := assets.ReadFile("assets/Inter-SemiBold.ttf")
	if e != nil {
		return nil, e
	}
	clockFont, e := opentype.Parse(rawLatin)
	if e != nil {
		return nil, e
	}
	rawLabels, e := assets.ReadFile("assets/Inter-Medium.ttf")
	if e != nil {
		return nil, e
	}
	labelFont, e := opentype.Parse(rawLabels)
	if e != nil {
		return nil, e
	}
	mark, e := loadIcon("ya-mark-inverse.png", markSize)
	if e != nil {
		return nil, e
	}
	r := &Renderer{mark: mark, canvas: image.NewRGBA(image.Rect(0, 0, 960, 480))}
	// The calendar is checked by a test. If it ever failed to load, the panel
	// says the data needs updating instead of taking the whole screen down.
	if raw, e := assets.ReadFile("assets/yzrs-garbage.json"); e == nil {
		if g, e := parseGarbage(raw); e == nil {
			r.garbage = g
		} else {
			slog.Warn("yzrs garbage calendar unreadable")
		}
	}
	for _, spec := range []struct {
		source *opentype.Font
		size   float64
		target *font.Face
	}{
		{f, 24, &r.normal}, {f, 16, &r.small}, {f, 22, &r.body}, {clockFont, clockSize, &r.large}, {labelFont, 24, &r.latin}, {labelFont, 16, &r.latinSmall}, {f, 64, &r.title},
		{f, 20, &r.kind}, {f, 18, &r.row}, {labelFont, 18, &r.rowLatin},
	} {
		face, err := opentype.NewFace(spec.source, &opentype.FaceOptions{Size: spec.size, DPI: 72, Hinting: font.HintingFull})
		if err != nil {
			r.Close()
			return nil, err
		}
		*spec.target = face
	}
	return r, nil
}
func (r *Renderer) Close() {
	for _, face := range []font.Face{r.normal, r.small, r.body, r.large, r.latin, r.latinSmall, r.title, r.kind, r.row, r.rowLatin} {
		if face != nil {
			face.Close()
		}
	}
}

// Keep complete mixed/Japanese strings on the accepted Japanese face.
func (r *Renderer) faceFor(text string, face font.Face) font.Face {
	for _, ch := range text {
		if ch < 32 || ch > 126 {
			return face
		}
	}
	switch face {
	case r.normal:
		return r.latin
	case r.small:
		return r.latinSmall
	case r.row:
		return r.rowLatin
	}
	return face
}
func (r *Renderer) HasGlyph(ch rune) bool { _, _, ok := r.normal.GlyphBounds(ch); return ok }

// Yajirushi palette B on a dark ground (owner decision 2026-12-21): text is
// kinari paper, the accent is terracotta, lightened so it reads on the dark
// ground. Every other colour is a tint of paper over ground, so no new hue is
// introduced.
var ground = color.RGBA{0x12, 0x18, 0x1f, 255}   // deep navy-sumi ground
var paper = color.RGBA{0xf0, 0xeb, 0xe3, 255}    // kinari text
var rust = color.RGBA{0xd9, 0x7e, 0x57, 255}     // terracotta for lines, marks and accents
var rustDeep = color.RGBA{0xa9, 0x4f, 0x30, 255} // terracotta fill behind paper text
var paperDim = blendColor(paper, ground, 38)     // secondary text
var rule = blendColor(paper, ground, 80)         // borders, quiet dividers
var tile = blendColor(paper, ground, 92)         // button fill
var tabOn = blendColor(rustDeep, ground, 62)     // selected tab fill: dark, tinted terracotta

func blendColor(a, b color.RGBA, weight int) color.RGBA {
	return color.RGBA{
		R: uint8((int(a.R)*(100-weight) + int(b.R)*weight + 50) / 100),
		G: uint8((int(a.G)*(100-weight) + int(b.G)*weight + 50) / 100),
		B: uint8((int(a.B)*(100-weight) + int(b.B)*weight + 50) / 100),
		A: 255,
	}
}

func rect(dst draw.Image, box image.Rectangle, c color.Color) {
	draw.Draw(dst, box, image.NewUniform(c), image.Point{}, draw.Src)
}
func (r *Renderer) text(dst draw.Image, x, y, width int, s string, f font.Face, c color.Color) {
	f = r.faceFor(s, f)
	s = strings.Map(func(ch rune) rune {
		if ch < ' ' || ch == 127 {
			return ' '
		}
		if _, _, ok := f.GlyphBounds(ch); !ok {
			return '?'
		} // Unsupported symbols never produce missing-glyph boxes.
		return ch
	}, s)
	if font.MeasureString(f, s).Ceil() > width {
		chars := []rune(s)
		for len(chars) > 0 && font.MeasureString(f, string(chars)+"…").Ceil() > width {
			chars = chars[:len(chars)-1]
		}
		s = string(chars) + "…"
	}
	d := font.Drawer{Dst: dst, Src: image.NewUniform(c), Face: f, Dot: fixed.P(x, y)}
	d.DrawString(s)
}
func Count(n *int64) string {
	if n == nil {
		return "—"
	}
	v := fmt.Sprint(*n)
	start := 0
	if strings.HasPrefix(v, "-") {
		start = 1
	}
	for i := len(v) - 3; i > start; i -= 3 {
		v = v[:i] + "," + v[i:]
	}
	return v
}
func percent(n *float64) string {
	if n == nil {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", *n)
}

func aiStatus(a *AI, now time.Time, dataStatus string) string {
	// Vault transport and PC measurement freshness are independent.
	if a.Live(now) {
		return "LIVE"
	}
	return "STALE"
}

// vaultHUDStatus qualifies the Vault-only freshness state without changing
// internal LIVE/STALE/OFFLINE/LKG semantics used by AI and HOST.
func vaultHUDStatus(status string) string {
	switch status {
	case "LIVE":
		return "VAULT OK"
	case "STALE":
		return "VAULT STALE"
	default:
		return status
	}
}

func snapshotLabel(s *Snapshot) string {
	return "SNAP " + s.Generated.In(JST).Format("01/02 15:04")
}

type Frame struct {
	Now      time.Time
	Mode     int
	Data     View
	Voice    PTTView
	Deck     string
	Weather  Weather
	Route    RouteNotice // where the last keyword utterance went (phase 2B)
	WakeOn   bool        // phase 3B: the wake word is listened for
	WakeWord string      // phase 3B: the phrase on trial, for the VOICE tab
	Standby  bool        // 2026-12-09: the screen is kept dark until tapped
}

// shiftWave is one coordinate of the burn-in drift; the two axes read it a
// quarter turn apart, so the picture walks a small circle, one step a minute.
var shiftWave = [8]int{0, 1, 2, 1, 0, -1, -2, -1}

// pixelShift is how far the whole picture is moved at a time: at most
// pixelShiftMax in each direction, a new position every minute. Touch areas
// stay where they are; they are larger than the shift.
func pixelShift(now time.Time) image.Point {
	m := int(now.Unix() / 60)
	return image.Pt(shiftWave[m%8], shiftWave[(m+2)%8])
}

// edgeFade[i] is how much of column fadeLeft+i is taken away (255 = black).
var edgeFade = func() (a [960 - fadeLeft]uint8) {
	n := len(a)
	for i := range a {
		t := float64(i+1) / float64(n)
		a[i] = uint8(255*t*t*(3-2*t) + 0.5) // smoothstep: soft start, black at the edge
	}
	return
}()

// fadeEdge darkens the right edge towards black. It runs after the shift, so
// the fade itself never moves.
func fadeEdge(dst draw.Image) {
	b := dst.Bounds()
	if img, ok := dst.(*image.RGBA); ok {
		for y := b.Min.Y; y < b.Max.Y; y++ {
			for x := max(fadeLeft, b.Min.X); x < min(960, b.Max.X); x++ {
				keep := 255 - int(edgeFade[x-fadeLeft])
				i := img.PixOffset(x, y)
				img.Pix[i] = uint8(int(img.Pix[i]) * keep / 255)
				img.Pix[i+1] = uint8(int(img.Pix[i+1]) * keep / 255)
				img.Pix[i+2] = uint8(int(img.Pix[i+2]) * keep / 255)
			}
		}
		return
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := max(fadeLeft, b.Min.X); x < min(960, b.Max.X); x++ {
			keep := uint32(255 - int(edgeFade[x-fadeLeft]))
			c := color.RGBAModel.Convert(dst.At(x, y)).(color.RGBA)
			dst.Set(x, y, color.RGBA{uint8(uint32(c.R) * keep / 255), uint8(uint32(c.G) * keep / 255), uint8(uint32(c.B) * keep / 255), 255})
		}
	}
}

// Draw uses the same native raster path in the daemon and the PC screenshot tool.
// Target dimensions are deliberately fixed: the accepted Show 5 design is 960 × 480.
// The picture is composed off screen, copied shifted by pixelShift, and only then
// is the right edge faded to black.
func (r *Renderer) Draw(dst draw.Image, f Frame) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.drawScreen(r.canvas, f)
	rect(dst, image.Rect(0, 0, 960, 480), ground)
	draw.Draw(dst, r.canvas.Bounds().Add(pixelShift(f.Now)), r.canvas, image.Point{}, draw.Src)
	fadeEdge(dst)
}

func (r *Renderer) drawScreen(dst draw.Image, f Frame) {
	now := f.Now.In(JST)
	mode := f.Mode
	if mode < 0 || mode >= len(Modes) {
		mode = ModeClock
	}
	rect(dst, image.Rect(0, 0, 960, 480), ground)
	// The header is the same on both tabs.
	draw.Draw(dst, r.mark.Bounds().Add(image.Pt(hudLeft, 14)), r.mark, image.Point{}, draw.Over)
	r.text(dst, hudLeft+markSize+10, 42, 150, "YZRS / TECHO5", r.small, paper)
	r.text(dst, 256, 42, 430, "PERSONAL DASHBOARD", r.small, paperDim)
	// The connection dot and SETUP share the top right, inside contentRight.
	r.drawConnection(dst, f.Voice.Connected)
	r.text(dst, setupLabelX, 42, contentRight-setupLabelX, "SETUP", r.small, paperDim)
	r.text(dst, hudLeft, 422, hudWidth, vaultHUDStatus(f.Data.Status), r.small, paper)
	if f.Data.Snapshot != nil {
		r.text(dst, hudLeft, 445, hudWidth, snapshotLabel(f.Data.Snapshot), r.small, paperDim)
	}
	switch mode {
	case ModeClock:
		zoneWidth := zoneRight - zoneLeft
		r.center(dst, zoneLeft, clockBaseline, zoneWidth, now.Format("15:04"), r.large, paper)
		r.center(dst, zoneLeft, dateBaseline, zoneWidth, now.Format("2006年01月02日")+"  "+weekdayJP[now.Weekday()]+"曜日", r.normal, paperDim)
		r.drawWeather(dst, f.Weather, now, zoneLeft, zoneRight)
		rect(dst, image.Rect(panelLeft-12, 76, panelLeft-11, 466), rule)
		r.drawGarbage(dst, now)
	case ModeVoice:
		r.text(dst, contentLeft, 100, contentWidth, "VOICE / WINDOWS PTT", r.normal, rust)
		phase := f.Voice.Phase
		if phase == "" {
			phase = "IDLE"
		}
		r.text(dst, contentLeft, 165, contentWidth, phase, r.normal, paper)
		status := "PC CLIENT UNAVAILABLE"
		if f.Voice.Connected {
			status = "PC CLIENT ACTIVE"
		}
		r.text(dst, contentLeft, 215, contentWidth, status, r.normal, paperDim)
		r.text(dst, contentLeft, 260, contentWidth, "F8 を押して話す / 離して文字起こし", r.normal, paper)
		r.text(dst, contentLeft, 310, contentWidth, "VOICE は Windows クライアントを起動します。", r.normal, paperDim)
		if label, ok := routeLabel(f.Route, f.Now); ok {
			line := label
			if f.Route.Text != "" {
				line += "：" + f.Route.Text
			}
			// Short of the standby switch's caption on the right (2026-12-09).
			r.text(dst, contentLeft, 356, standbyToggle.Min.X-contentLeft-24, line, r.normal, rust)
		}
		r.drawWakeToggle(dst, f)
		r.drawStandbyToggle(dst, f)
	}
	for i, name := range Modes {
		box := NavBounds(i)
		iconColor, labelColor := paperDim, paperDim
		if i == mode {
			// Dark face, terracotta frame, kinari letters.
			roundedRect(dst, box.Inset(-2), 14, rust)
			roundedRect(dst, box, 12, tabOn)
			iconColor, labelColor = rust, paper
		} else {
			roundedRect(dst, box, 12, rule)
			roundedRect(dst, box.Inset(1), 11, tile)
		}
		drawNavIcon(dst, i, (box.Min.X+box.Max.X)/2, box.Min.Y+29, iconColor)
		r.center(dst, box.Min.X, box.Min.Y+69, box.Dx(), name, r.small, labelColor)
	}
	if f.Voice.Wake {
		r.drawListening(dst)
	}
}

var weekdayJP = [7]string{"日", "月", "火", "水", "木", "金", "土"}

// NavBounds is the drawn tile; its touch area (navHit) is a little larger. The
// two tabs sit to the left, right of the Vault status block.
func NavBounds(mode int) image.Rectangle { return image.Rect(236+mode*124, 380, 346+mode*124, 466) }

// navHit is where a tab answers a touch: the tile plus half of each gap, down to
// the bottom edge of the screen. Taps just outside a tile's edge were missed on
// the device (2026-12-03).
func navHit(mode int) image.Rectangle {
	b := NavBounds(mode)
	left, right := b.Min.X-7, b.Max.X+7
	if mode == 0 {
		left = b.Min.X - 14
	}
	if mode == len(Modes)-1 {
		right = b.Max.X + 14
	}
	return image.Rect(left, b.Min.Y-8, right, 480)
}

func ModeAt(x, y int) (int, bool) {
	for i := range Modes {
		if image.Pt(x, y).In(navHit(i)) {
			return i, true
		}
	}
	return 0, false
}
