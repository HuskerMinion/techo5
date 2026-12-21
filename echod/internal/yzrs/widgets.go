package yzrs

import (
	"bytes"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"time"

	xdraw "golang.org/x/image/draw"
)

// loadIcon decodes a bundled icon (kinari lines on transparent) and scales its
// drawn part to fit size x size, keeping its shape. It runs once at start.
func loadIcon(name string, size int) (*image.RGBA, error) {
	raw, e := assets.ReadFile("assets/" + name)
	if e != nil {
		return nil, e
	}
	src, e := png.Decode(bytes.NewReader(raw))
	if e != nil {
		return nil, e
	}
	b := opaqueBounds(src)
	w, h := size, size
	if b.Dx() > b.Dy() {
		h = (b.Dy()*size + b.Dx()/2) / b.Dx()
	} else {
		w = (b.Dx()*size + b.Dy()/2) / b.Dy()
	}
	dst := image.NewRGBA(image.Rect(0, 0, size, size))
	at := image.Rect((size-w)/2, (size-h)/2, (size-w)/2+w, (size-h)/2+h)
	xdraw.CatmullRom.Scale(dst, at, src, b, xdraw.Src, nil)
	return dst, nil
}

func opaqueBounds(img image.Image) image.Rectangle {
	b := img.Bounds()
	out := image.Rectangle{}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			if _, _, _, a := img.At(x, y).RGBA(); a > 0 {
				out = out.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	if out.Empty() {
		return b
	}
	return out
}

// RouteNotice is where the PC bridge sent the last utterance: "muse", "cc",
// "memo" or "paste". Text is empty for paste.
type RouteNotice struct {
	Dest, Text string
	At         time.Time
}

// routeShown is how long a route notice stays on the VOICE screen.
const routeShown = 15 * time.Second

func routeLabel(n RouteNotice, now time.Time) (string, bool) {
	if n.At.IsZero() || now.Sub(n.At) > routeShown || now.Before(n.At.Add(-time.Minute)) {
		return "", false
	}
	switch n.Dest {
	case "muse":
		return "Muse へ送りました", true
	case "cc":
		return "Claude へ送りました", true
	case "memo":
		return "メモに記録しました", true
	case "paste":
		return "paste しました", true
	}
	return "", false
}

func dot(dst draw.Image, cx, cy, radius int, c color.Color) {
	for y := -radius; y <= radius; y++ {
		for x := -radius; x <= radius; x++ {
			if x*x+y*y <= radius*radius {
				dst.Set(cx+x, cy+y, c)
			}
		}
	}
}

// 2026-12-21: SETUP and the connection dot sit left of contentRight, so nothing
// bright stays at the right edge of the panel.
const setupLabelX = 816

// SetupAt is where a tap opens the settings sheet (upstream's), around the SETUP label.
func SetupAt(x, y int) bool {
	return image.Pt(x, y).In(image.Rect(setupLabelX-10, 0, contentRight+8, 60))
}

// connectionDot replaces the 更新 button. Filled: the PC bridge is connected on
// the persistent /ptt link. Hollow ring: not connected.
var connectionDot = image.Pt(setupLabelX-30, 35)

func (r *Renderer) drawConnection(dst draw.Image, connected bool) {
	if connected {
		dot(dst, connectionDot.X, connectionDot.Y, 7, paper)
		return
	}
	dot(dst, connectionDot.X, connectionDot.Y, 7, paperDim)
	dot(dst, connectionDot.X, connectionDot.Y, 5, ground)
}

// Phase 3B: the wake word switch on the VOICE tab, and the big listening sign a
// turn opened by the wake word shows on every tab. The switches end at contentRight.
var wakeToggle = image.Rect(contentRight-272, 140, contentRight, 196)

// WakeToggleAt reports whether a tap on the given tab is on the wake switch.
func WakeToggleAt(mode, x, y int) bool {
	return mode == ModeVoice && image.Pt(x, y).In(wakeToggle.Inset(-8))
}

// drawToggle is a switch: terracotta with kinari letters when on, a quiet dark
// tile when off.
func (r *Renderer) drawToggle(dst draw.Image, box image.Rectangle, label string, on bool) {
	fill, fg, border := tile, paperDim, rule
	if on {
		fill, fg, border = rustDeep, paper, rust
	}
	roundedRect(dst, box, 12, border)
	roundedRect(dst, box.Inset(1), 11, fill)
	r.center(dst, box.Min.X, box.Min.Y+37, box.Dx(), label, r.normal, fg)
}

func (r *Renderer) drawWakeToggle(dst draw.Image, f Frame) {
	label := "呼びかけ OFF"
	if f.WakeOn {
		label = "呼びかけ ON"
	}
	r.drawToggle(dst, wakeToggle, label, f.WakeOn)
	if f.WakeWord != "" {
		r.center(dst, wakeToggle.Min.X, wakeToggle.Max.Y+28, wakeToggle.Dx(), "語: "+f.WakeWord+"（試行）", r.small, paperDim)
	}
}

// 2026-12-09: the standby switch on the VOICE tab, under the wake switch. On,
// the screen stays dark until it is tapped (display/yzrs.go).
var standbyToggle = image.Rect(contentRight-272, 256, contentRight, 312)

// StandbyToggleAt reports whether a tap on the given tab is on the standby switch.
func StandbyToggleAt(mode, x, y int) bool {
	return mode == ModeVoice && image.Pt(x, y).In(standbyToggle.Inset(-8))
}

func (r *Renderer) drawStandbyToggle(dst draw.Image, f Frame) {
	label := "スタンバイ OFF"
	if f.Standby {
		label = "スタンバイ ON"
	}
	r.drawToggle(dst, standbyToggle, label, f.Standby)
	r.center(dst, standbyToggle.Min.X, standbyToggle.Max.Y+28, standbyToggle.Dx(), "タップするまで画面を消す", r.small, paperDim)
}

func (r *Renderer) drawListening(dst draw.Image) {
	box := image.Rect(170, 110, 790, 350)
	roundedRect(dst, box.Inset(-4), 26, rust)
	roundedRect(dst, box, 22, tile)
	r.center(dst, box.Min.X, box.Min.Y+118, box.Dx(), "聞いています", r.title, paper)
	r.center(dst, box.Min.X, box.Min.Y+182, box.Dx(), "呼びかけで開きました。話し終えると止まります", r.normal, paperDim)
}
