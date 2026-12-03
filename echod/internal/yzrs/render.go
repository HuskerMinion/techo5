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

//go:embed assets/MPLUS1p-Regular.ttf assets/Inter-SemiBold.ttf assets/Inter-Medium.ttf assets/bird-techo5.png
var assets embed.FS
var Modes = [4]string{"CLOCK", "TODAY", "AI", "VOICE"}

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
	normal, small, large, latin, latinSmall font.Face
	bird                                    *image.RGBA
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
	r := &Renderer{bird: bird}
	for _, spec := range []struct {
		source *opentype.Font
		size   float64
		target *font.Face
	}{
		{f, 24, &r.normal}, {f, 16, &r.small}, {clockFont, clockSize, &r.large}, {labelFont, 24, &r.latin}, {labelFont, 16, &r.latinSmall},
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
	for _, face := range []font.Face{r.normal, r.small, r.large, r.latin, r.latinSmall} {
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
// (#b5451b) and the reversed navy ground are not used in phase 1.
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

func todayHeading(s *Snapshot) string {
	if s == nil {
		return "TODAY / 活動"
	}
	local := s.Generated.In(JST)
	return fmt.Sprintf("TODAY / %d月%d日の活動", int(local.Month()), local.Day())
}

type Frame struct {
	Now     time.Time
	Mode    int
	Data    View
	Voice   PTTView
	Deck    string
	Weather Weather
	Refresh string
}

// Draw uses the same native raster path in the daemon and the PC screenshot tool.
// Target dimensions are deliberately fixed: the accepted Show 5 design is 960 × 480.
func (r *Renderer) Draw(dst draw.Image, f Frame) {
	rect(dst, image.Rect(0, 0, 960, 480), paper)
	now := f.Now.In(JST)
	mode := f.Mode
	if mode < 0 || mode > 3 {
		mode = 0
	}
	if mode == 0 {
		// The bird is the face of the CLOCK screen; the name moves beside it.
		draw.Draw(dst, r.bird.Bounds().Add(birdOrigin), r.bird, image.Point{}, draw.Over)
		r.text(dst, 108, 42, 140, "YZRS / TECHO5", r.small, navy)
	} else {
		r.text(dst, hudLeft, 40, hudWidth, "YZRS / TECHO5", r.small, navy)
	}
	r.text(dst, 256, 42, 430, "PERSONAL DASHBOARD", r.small, muted)
	button := RefreshBounds()
	roundedRect(dst, button, 8, rust)
	roundedRect(dst, button.Inset(2), 6, tile)
	label := "更新"
	if f.Refresh == "更新中" {
		label = "更新中"
	}
	r.center(dst, 710, 40, 118, label, r.small, rust)
	r.text(dst, 580, 72, 350, f.Refresh, r.small, muted)
	r.text(dst, 856, 42, 86, "SETUP", r.small, muted)
	var claude *Claude
	if s := f.Data.Snapshot; s != nil {
		claude = s.Claude
	}
	r.text(dst, hudLeft, 422, hudWidth, vaultHUDStatus(f.Data.Status), r.small, navy)
	if f.Data.Snapshot != nil {
		r.text(dst, hudLeft, 445, hudWidth, snapshotLabel(f.Data.Snapshot), r.small, muted)
	}
	switch mode {
	case 0:
		r.center(dst, 0, clockBaseline, 960, now.Format("15:04"), r.large, navy)
		r.center(dst, 0, dateBaseline, 960, now.Format("2006年01月02日")+"  "+[]string{"日", "月", "火", "水", "木", "金", "土"}[now.Weekday()]+"曜日", r.normal, muted)
		r.drawWeather(dst, f.Weather, now)
	case 1:
		s := f.Data.Snapshot
		r.text(dst, contentLeft, 100, contentWidth, todayHeading(s), r.normal, navy)
		if s == nil {
			r.text(dst, contentLeft, 157, contentWidth, "データがありません。更新をタップしてください。", r.normal, muted)
		} else {
			r.text(dst, contentLeft, 145, contentWidth, "NOTES +"+Count(s.Today.NewNotes)+"   COMMITS "+Count(s.Today.Commits), r.normal, ink)
			if len(s.Activity) == 0 {
				r.text(dst, contentLeft, 195, contentWidth, "この日の活動はありません。", r.normal, muted)
			}
			for i, a := range s.Activity {
				if i >= 3 {
					break
				}
				y := 190 + i*56
				r.text(dst, contentLeft, y, 72, a.At.In(JST).Format("15:04"), r.small, rust)
				lines := wrapTitle(a.Title, r.normal, contentWidth-83)
				for j, line := range lines {
					r.text(dst, contentLeft+83, y+j*26, contentWidth-83, line, r.normal, ink)
				}
			}
			if len(s.Activity) > 3 {
				r.text(dst, contentLeft, 364, contentWidth, fmt.Sprintf("ほか %d 件", len(s.Activity)-3), r.small, muted)
			}
		}
	case 2:
		r.drawClaudeTab(dst, claude, f.Now)
	case 3:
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
	}
	for i, name := range Modes {
		box := NavBounds(i)
		border, fill, iconColor := rule, tile, muted
		if i == mode {
			roundedRect(dst, box.Inset(-2), 14, rust)
			border, fill, iconColor = rust, paper, navy
		}
		roundedRect(dst, box, 12, border)
		roundedRect(dst, box.Inset(1), 11, fill)
		drawNavIcon(dst, i, (box.Min.X+box.Max.X)/2, box.Min.Y+29, iconColor, fill)
		labelColor := ink
		if i == mode {
			labelColor = navy
		}
		r.center(dst, box.Min.X, box.Min.Y+69, box.Dx(), name, r.small, labelColor)
	}
}

// One rectangle authority keeps visible tiles and touch targets identical.
func NavBounds(mode int) image.Rectangle { return image.Rect(346+mode*124, 380, 456+mode*124, 466) }
func RefreshBounds() image.Rectangle     { return image.Rect(710, 8, 828, 56) }
func ModeAt(x, y int) (int, bool) {
	for i := range Modes {
		if image.Pt(x, y).In(NavBounds(i)) {
			return i, true
		}
	}
	return 0, false
}
