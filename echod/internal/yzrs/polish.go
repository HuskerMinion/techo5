package yzrs

import (
	"fmt"
	"golang.org/x/image/font"
	"image"
	"image/color"
	"image/draw"
	"math"
	"strings"
	"time"
)

type Weather struct {
	Condition, Temp string
	Updated         time.Time
}

func (r *Renderer) center(dst draw.Image, x, y, width int, text string, face font.Face, c color.Color) {
	face = r.faceFor(text, face)
	r.text(dst, x+max(0, (width-font.MeasureString(face, text).Ceil())/2), y, width, text, face, c)
}

func roundedRect(dst draw.Image, b image.Rectangle, radius int, c color.Color) {
	for y := b.Min.Y; y < b.Max.Y; y++ {
		edge := min(y-b.Min.Y, b.Max.Y-1-y)
		inset := 0
		if edge < radius {
			d := float64(radius - edge)
			inset = radius - int(math.Sqrt(float64(radius*radius)-d*d))
		}
		rect(dst, image.Rect(b.Min.X+inset, y, b.Max.X-inset, y+1), c)
	}
}

func drawRing(dst draw.Image, cx, cy, radius, thickness int, remaining *float64, c color.Color) {
	valid := remaining != nil && !math.IsNaN(*remaining) && !math.IsInf(*remaining, 0) && *remaining >= 0 && *remaining <= 100
	for y := cy - radius; y <= cy+radius; y++ {
		for x := cx - radius; x <= cx+radius; x++ {
			dx, dy := float64(x-cx), float64(y-cy)
			d := math.Hypot(dx, dy)
			if d < float64(radius-thickness) || d > float64(radius) {
				continue
			}
			angle := math.Mod(math.Atan2(dy, dx)+math.Pi/2+2*math.Pi, 2*math.Pi)
			paint := color.Color(rule)
			if valid && angle < 2*math.Pi*(*remaining)/100 {
				paint = c
			}
			dst.Set(x, y, paint)
		}
	}
}

func line(dst draw.Image, x0, y0, x1, y1 int, c color.Color) {
	steps := max(abs(x1-x0), abs(y1-y0))
	if steps == 0 {
		dst.Set(x0, y0, c)
		return
	}
	for i := 0; i <= steps; i++ {
		x := x0 + (x1-x0)*i/steps
		y := y0 + (y1-y0)*i/steps
		rect(dst, image.Rect(x, y, x+2, y+2), c)
	}
}
func abs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// bg is the tile fill, used to cut the inside out of the MUSE bubble.
func drawNavIcon(dst draw.Image, mode, cx, cy int, c, bg color.Color) {
	switch mode {
	case ModeClock:
		full := 100.0
		drawRing(dst, cx, cy, 16, 2, &full, c)
		line(dst, cx, cy, cx, cy-9, c)
		line(dst, cx, cy, cx+8, cy+4, c)
	case ModeMuse:
		// A speech bubble with three lines of text.
		roundedRect(dst, image.Rect(cx-17, cy-14, cx+18, cy+10), 6, c)
		roundedRect(dst, image.Rect(cx-15, cy-12, cx+16, cy+8), 5, bg)
		for i := 0; i < 7; i++ {
			rect(dst, image.Rect(cx-9+i, cy+8+i, cx-1, cy+9+i), c)
		}
		for _, dy := range []int{-6, -1, 4} {
			line(dst, cx-9, cy+dy, cx+9, cy+dy, c)
		}
	case ModeVoice:
		roundedRect(dst, image.Rect(cx-6, cy-17, cx+7, cy+7), 6, c)
		line(dst, cx-12, cy, cx-12, cy+8, c)
		line(dst, cx+12, cy, cx+12, cy+8, c)
		line(dst, cx-12, cy+8, cx, cy+14, c)
		line(dst, cx, cy+14, cx+12, cy+8, c)
		line(dst, cx, cy+14, cx, cy+19, c)
	}
}

func weatherLabel(condition string) string {
	switch condition {
	case "sunny":
		return "晴れ"
	case "clear-night":
		return "晴れ（夜）"
	case "partlycloudy":
		return "晴れ時々曇り"
	case "cloudy":
		return "曇り"
	case "rainy", "rain":
		return "雨"
	case "pouring":
		return "強い雨"
	case "snowy", "snow":
		return "雪"
	case "snowy-rainy":
		return "みぞれ"
	case "fog":
		return "霧"
	case "lightning", "lightning-rainy":
		return "雷雨"
	case "windy", "windy-variant":
		return "風が強い"
	case "hail":
		return "ひょう"
	default:
		return "天気情報なし"
	}
}

// drawWeather centres the weather line in the clock zone (x 0 to zone).
func (r *Renderer) drawWeather(dst draw.Image, w Weather, now time.Time, zone int) {
	label := weatherLabel(w.Condition)
	if label == "天気情報なし" || w.Temp == "" || (!w.Updated.IsZero() && (now.Sub(w.Updated) > 3*time.Hour || w.Updated.After(now.Add(5*time.Minute)))) {
		r.center(dst, 0, weatherBaseline, zone, "天気情報を取得できません", r.normal, muted)
		return
	}
	text := w.Temp + "  " + label
	if !w.Updated.IsZero() && now.Sub(w.Updated) > 45*time.Minute {
		text += fmt.Sprintf(" / %d分前", int(now.Sub(w.Updated).Minutes()))
	}
	width := font.MeasureString(r.normal, text).Ceil() + 58
	x := (zone - width) / 2
	// Small native weather mark, without depending on symbol-font coverage.
	cx, cy := x+18, weatherBaseline-9
	if w.Condition == "clear-night" {
		for y := cy - 13; y <= cy+13; y++ {
			for x := cx - 13; x <= cx+13; x++ {
				if (x-cx)*(x-cx)+(y-cy)*(y-cy) <= 169 && (x-cx-6)*(x-cx-6)+(y-cy+4)*(y-cy+4) > 144 {
					dst.Set(x, y, rust)
				}
			}
		}
	} else if w.Condition == "sunny" {
		full := 100.0
		drawRing(dst, cx, cy, 9, 2, &full, rust)
		for i := 0; i < 8; i++ {
			a := float64(i) * math.Pi / 4
			line(dst, cx+int(13*math.Cos(a)), cy+int(13*math.Sin(a)), cx+int(17*math.Cos(a)), cy+int(17*math.Sin(a)), rust)
		}
	} else {
		roundedRect(dst, image.Rect(cx-17, cy-4, cx+18, cy+9), 6, rust)
		roundedRect(dst, image.Rect(cx-10, cy-12, cx+9, cy+9), 8, rust)
		if strings.Contains(w.Condition, "rain") || w.Condition == "pouring" {
			for _, dx := range []int{-10, 0, 10} {
				line(dst, cx+dx, cy+13, cx+dx-3, cy+18, rust)
			}
		}
	}
	r.text(dst, x+48, weatherBaseline, zone-x-48, text, r.normal, ink)
}
