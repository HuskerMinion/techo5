package yzrs

import (
	"bytes"
	"embed"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

//go:embed assets/MPLUS1p-Regular.ttf assets/Inter-SemiBold.ttf assets/Inter-Medium.ttf assets/bird-techo5.png assets/bird-a1-inverse.png assets/ya-mark-inverse.png
var assets embed.FS

// Phase 2 (2026-12): TODAY is retired and the AI tab became MUSE. Only the
// display changed; every lane is still received, validated and stored.
var Modes = [3]string{"CLOCK", "MUSE", "VOICE"}

const (
	ModeClock = iota
	ModeMuse
	ModeVoice
)

// hudLeft/hudWidth now only bound the bottom-left Vault status block. The left
// Claude/Times rail was removed from the display in phase 1 (2026-12); the
// claude and times lanes are still received, validated and stored.
const hudLeft, hudWidth = 36, 176

// Tab content spans the full width now that the left rail is gone.
const contentLeft, contentWidth = 48, 864

// clockSize makes the digit glyph about 140px tall (Inter SemiBold "0").
const clockSize = 190

// clockBaseline, dateBaseline and weatherBaseline lay out the CLOCK tab.
const clockBaseline, dateBaseline, weatherBaseline = 232, 284, 334

// birdFrame is the outer size of the bird's square frame on screen. The source
// image (109x108, frame about 77px) is only ever scaled down, never enlarged.
const birdFrame, birdSourceFrame = 64, 77

// birdOrigin places the scaled bird so its frame sits in the top-left corner,
// beak pointing right towards the clock.
var birdOrigin = image.Pt(14, -9)

type Renderer struct {
	normal, small, body, large, latin, latinSmall, title font.Face
	bird, museIcon, userIcon                             *image.RGBA
	timeline                                             timelineCache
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
	bird, e := loadBird()
	if e != nil {
		return nil, e
	}
	museIcon, e := loadIcon("bird-a1-inverse.png")
	if e != nil {
		return nil, e
	}
	userIcon, e := loadIcon("ya-mark-inverse.png")
	if e != nil {
		return nil, e
	}
	r := &Renderer{bird: bird, museIcon: museIcon, userIcon: userIcon}
	for _, spec := range []struct {
		source *opentype.Font
		size   float64
		target *font.Face
	}{
		{f, 24, &r.normal}, {f, 16, &r.small}, {f, 22, &r.body}, {clockFont, clockSize, &r.large}, {labelFont, 24, &r.latin}, {labelFont, 16, &r.latinSmall}, {f, 64, &r.title},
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
	for _, face := range []font.Face{r.normal, r.small, r.body, r.large, r.latin, r.latinSmall, r.title} {
		if face != nil {
			face.Close()
		}
	}
}

// loadBird decodes the techo5 bird mark (navy on transparent, cut from the
// official logo sheet) and scales it once so its frame is birdFrame pixels.
func loadBird() (*image.RGBA, error) {
	raw, e := assets.ReadFile("assets/bird-techo5.png")
	if e != nil {
		return nil, e
	}
	src, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	b := src.Bounds()
	w := (b.Dx()*birdFrame + birdSourceFrame/2) / birdSourceFrame
	h := (b.Dy()*birdFrame + birdSourceFrame/2) / birdSourceFrame
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.CatmullRom.Scale(dst, dst.Bounds(), src, b, xdraw.Src, nil)
	return dst, nil
}

// Keep complete mixed/Japanese strings on the accepted Japanese face.
func (r *Renderer) faceFor(text string, face font.Face) font.Face {
	for _, ch := range text {
		if ch < 32 || ch > 126 {
			return face
		}
	}
	if face == r.normal {
		return r.latin
	}
	if face == r.small {
		return r.latinSmall
	}
	return face
}
func (r *Renderer) HasGlyph(ch rune) bool { _, _, ok := r.normal.GlyphBounds(ch); return ok }

// Yajirushi palette B (owner decision 2026-12-01). Every other colour below is
// a tint of sumi ink over kinari paper, so no new hue is introduced. Shu
// (#b5451b) is not used. From phase 2 the navy ground carries the timeline
// (see timeline_render.go for its kinari tints).
var paper = color.RGBA{0xf0, 0xeb, 0xe3, 255} // kinari ground
var navy = color.RGBA{0x1b, 0x25, 0x30, 255}  // clock, headings, active tab, status
var rust = color.RGBA{0xa6, 0x5f, 0x3f, 255}  // terracotta accent and selection
var ink = color.RGBA{0x1c, 0x1a, 0x16, 255}   // sumi body text
var muted = blendColor(ink, paper, 35)        // secondary text
var rule = blendColor(ink, paper, 80)         // tile borders, empty ring track
var tile = blendColor(ink, paper, 95)         // tile and button fill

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
	Timeline []Post      // newest first
	Scroll   int         // index of the first post shown
	Route    RouteNotice // where the last keyword utterance went (phase 2B)
	WakeOn   bool        // phase 3B: the wake word is listened for
	WakeWord string      // phase 3B: the phrase on trial, for the VOICE tab
}

// Draw uses the same native raster path in the daemon and the PC screenshot tool.
// Target dimensions are deliberately fixed: the accepted Show 5 design is 960 × 480.
func (r *Renderer) Draw(dst draw.Image, f Frame) {
	now := f.Now.In(JST)
	mode := f.Mode
	if mode < 0 || mode >= len(Modes) {
		mode = ModeClock
	}
	// Two zones on CLOCK: kinari clock on the left, navy timeline on the right.
	// MUSE is navy throughout, VOICE kinari throughout.
	fg, dim := navy, muted
	switch mode {
	case ModeClock:
		rect(dst, image.Rect(0, 0, railLeft, 480), paper)
		rect(dst, image.Rect(railLeft, 0, 960, 480), navy)
	case ModeMuse:
		rect(dst, image.Rect(0, 0, 960, 480), navy)
		fg, dim = paper, paperDim
	default:
		rect(dst, image.Rect(0, 0, 960, 480), paper)
	}
	switch mode {
	case ModeClock:
		// The bird is the face of the CLOCK screen; the name moves beside it.
		draw.Draw(dst, r.bird.Bounds().Add(birdOrigin), r.bird, image.Point{}, draw.Over)
		r.text(dst, 108, 42, 140, "YZRS / TECHO5", r.small, navy)
		r.text(dst, 256, 42, railLeft-272, "PERSONAL DASHBOARD", r.small, muted)
	case ModeVoice:
		r.text(dst, hudLeft, 40, hudWidth, "YZRS / TECHO5", r.small, navy)
		r.text(dst, 256, 42, 430, "PERSONAL DASHBOARD", r.small, muted)
	}
	// The connection dot and SETUP share the top right on every tab.
	onNavy := mode != ModeVoice
	r.drawConnection(dst, f.Voice.Connected, onNavy)
	setupColor := color.Color(muted)
	if onNavy {
		setupColor = paperDim
	}
	r.text(dst, 856, 42, 86, "SETUP", r.small, setupColor)
	r.text(dst, hudLeft, 422, hudWidth, vaultHUDStatus(f.Data.Status), r.small, fg)
	if f.Data.Snapshot != nil {
		r.text(dst, hudLeft, 445, hudWidth, snapshotLabel(f.Data.Snapshot), r.small, dim)
	}
	switch mode {
	case ModeClock:
		r.center(dst, 0, clockBaseline, railLeft, now.Format("15:04"), r.large, navy)
		r.center(dst, 0, dateBaseline, railLeft, now.Format("2006年01月02日")+"  "+[]string{"日", "月", "火", "水", "木", "金", "土"}[now.Weekday()]+"曜日", r.normal, muted)
		r.drawWeather(dst, f.Weather, now, railLeft)
		r.drawRail(dst, f)
	case ModeMuse:
		r.drawMuse(dst, f)
	case ModeVoice:
		r.text(dst, contentLeft, 100, contentWidth, "VOICE / WINDOWS PTT", r.normal, navy)
		phase := f.Voice.Phase
		if phase == "" {
			phase = "IDLE"
		}
		r.text(dst, contentLeft, 165, contentWidth, phase, r.normal, ink)
		status := "PC CLIENT UNAVAILABLE"
		if f.Voice.Connected {
			status = "PC CLIENT ACTIVE"
		}
		r.text(dst, contentLeft, 215, contentWidth, status, r.normal, muted)
		r.text(dst, contentLeft, 260, contentWidth, "F8 を押して話す / 離して文字起こし", r.normal, ink)
		r.text(dst, contentLeft, 310, contentWidth, "VOICE は Windows クライアントを起動します。", r.normal, muted)
		if label, ok := routeLabel(f.Route, f.Now); ok {
			line := label
			if f.Route.Text != "" {
				line += "：" + f.Route.Text
			}
			r.text(dst, contentLeft, 356, contentWidth, line, r.normal, navy)
		}
		r.drawWakeToggle(dst, f)
	}
	for i, name := range Modes {
		box := NavBounds(i)
		border, fill, iconColor, labelColor := rule, tile, muted, ink
		if mode == ModeMuse {
			border, fill, iconColor, labelColor = railRule, navyTile, paperDim, paper
		}
		if i == mode {
			roundedRect(dst, box.Inset(-2), 14, rust)
			border, fill, iconColor, labelColor = rust, paper, navy, navy
			if mode == ModeMuse {
				fill, iconColor, labelColor = navy, paper, paper
			}
		}
		roundedRect(dst, box, 12, border)
		roundedRect(dst, box.Inset(1), 11, fill)
		drawNavIcon(dst, i, (box.Min.X+box.Max.X)/2, box.Min.Y+29, iconColor, fill)
		r.center(dst, box.Min.X, box.Min.Y+69, box.Dx(), name, r.small, labelColor)
	}
	if f.Voice.Wake {
		r.drawListening(dst)
	}
}

// NavBounds is the drawn tile; its touch area (navHit) is a little larger. The
// three tabs stay inside the clock zone so they never cover the timeline.
func NavBounds(mode int) image.Rectangle { return image.Rect(236+mode*124, 380, 346+mode*124, 466) }

// navHit is where a tab answers a touch: the tile plus half of each gap, down to
// the bottom edge of the screen, and for the last tab up to the rail. Taps just
// outside a tile's edge were missed on the device (2026-12-03).
func navHit(mode int) image.Rectangle {
	b := NavBounds(mode)
	left, right := b.Min.X-7, b.Max.X+7
	if mode == 0 {
		left = b.Min.X - 14
	}
	if mode == len(Modes)-1 {
		right = railLeft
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
