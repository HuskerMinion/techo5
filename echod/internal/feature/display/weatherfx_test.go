//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// Active and calm conditions map to their sky effects, and the setting turns every one of them still.
func TestSkiesForConditions(t *testing.T) {
	defer weatherAnimation.Store(weatherAnimation.Load())
	weatherAnimation.Store(true)
	want := map[string]skyFx{
		"rainy":                fxRain,
		"pouring":              fxPour,
		"snowy":                fxSnow,
		"snowy-rainy":          fxSleet,
		"hail":                 fxHail,
		"lightning-rainy":      fxStorm,
		"fog":                  fxFog,
		"windy":                fxWind,
		"sunny":                fxClear,
		"clear-night":          fxClearNight,
		"cloudy":               fxCloudy,
		"partlycloudy":         fxCloudy,
		home.PartlyCloudyNight: fxCloudy,
		"":                     fxNone,
	}
	for cond, w := range want {
		if got := skyNow(cond); got != w {
			t.Errorf("%q: sky %d, want %d", cond, got, w)
		}
	}
	weatherAnimation.Store(false)
	for _, cond := range []string{"pouring", "sunny", "clear-night", "cloudy", "partlycloudy"} {
		if skyNow(cond) != fxNone {
			t.Errorf("%q: the setting off still moves the sky", cond)
		}
	}
}

// Rain moves between frames, and a still sky draws nothing at all.
func TestTheSkyMoves(t *testing.T) {
	at := time.Date(2026, 9, 25, 7, 0, 0, 0, time.UTC)
	frame := func(fx skyFx, when time.Time) *image.RGBA {
		p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
		p.sky(fx, when, p.dst.Rect, image.Rect(400, 60, 470, 400))
		return p.dst
	}
	a, b := frame(fxRain, at), frame(fxRain, at.Add(fxFrame))
	if bytes.Equal(a.Pix, b.Pix) {
		t.Error("the rain did not move between frames")
	}
	if blank := frame(fxNone, at); !bytes.Equal(blank.Pix, image.NewRGBA(blank.Rect).Pix) {
		t.Error("a still sky drew something")
	}
}

// Calm skies pace at calmFxFrame (at least as slow as artFxFrame) and slow to once a second on a
// clear day when no flock is crossing.
func TestCalmSkyPacing(t *testing.T) {
	if calmFxFrame < artFxFrame {
		t.Fatalf("calmFxFrame (%v) is faster than artFxFrame (%v)", calmFxFrame, artFxFrame)
	}
	base := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	if got := fxPace(fxNone, base); got != 0 {
		t.Errorf("fxPace(fxNone) = %v, want 0", got)
	}
	if got := fxPace(fxRain, base); got != fxFrame {
		t.Errorf("fxPace(fxRain) = %v, want %v", got, fxFrame)
	}
	for _, fx := range []skyFx{fxCloudy, fxClearNight} {
		if got := fxPace(fx, base); got != calmFxFrame {
			t.Errorf("fxPace(%d) = %v, want %v", fx, got, calmFxFrame)
		}
	}
	var quiet, active time.Time
	for s := range int(birdPeriod) {
		when := base.Add(time.Duration(s) * time.Second)
		secs := float64(when.UnixMilli()) / 1000
		if birdsActive(secs) && active.IsZero() {
			active = when
		}
		if !birdsActive(secs) && !birdsActive(secs+1) && quiet.IsZero() {
			quiet = when
		}
	}
	if active.IsZero() || quiet.IsZero() {
		t.Fatalf("expected both active (%v) and quiet (%v) clear-day times in one window", active, quiet)
	}
	if got := fxPace(fxClear, quiet); got != time.Second {
		t.Errorf("fxPace(fxClear, quiet) = %v, want 1s", got)
	}
	if got := fxPace(fxClear, active); got != calmFxFrame {
		t.Errorf("fxPace(fxClear, active) = %v, want %v", got, calmFxFrame)
	}
}

// Clear-day birds appear rarely, cross deterministically over a few seconds, and allocate nothing.
func TestCalmSkyBirds(t *testing.T) {
	base := time.Date(2026, 9, 25, 13, 0, 0, 0, time.UTC)
	const span = 600 // ten minutes
	activeSecs := 0
	var firstActive, firstQuiet time.Time
	for s := range span {
		when := base.Add(time.Duration(s) * time.Second)
		if birdsActive(float64(when.UnixMilli()) / 1000) {
			activeSecs++
			if firstActive.IsZero() {
				firstActive = when
			}
		} else if firstQuiet.IsZero() {
			firstQuiet = when
		}
	}
	if activeSecs == 0 || activeSecs > span/10 {
		t.Fatalf("birds active %d of %d seconds, want rare crossings", activeSecs, span)
	}

	frame := func(when time.Time) *image.RGBA {
		p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
		p.sky(fxClear, when, p.dst.Rect, image.Rectangle{})
		return p.dst
	}
	blank := image.NewRGBA(image.Rect(0, 0, 960, 480))
	if got := frame(firstQuiet); !bytes.Equal(got.Pix, blank.Pix) {
		t.Error("clear day drew birds outside a crossing window")
	}
	mid := firstActive.Add(time.Second)
	a, a2, b := frame(mid), frame(mid), frame(mid.Add(calmFxFrame))
	if bytes.Equal(a.Pix, blank.Pix) {
		t.Error("clear day drew no birds during an active crossing")
	}
	if !bytes.Equal(a.Pix, a2.Pix) {
		t.Error("clear day birds are not deterministic at the same time")
	}
	if bytes.Equal(a.Pix, b.Pix) {
		t.Error("clear day birds did not move between frames")
	}

	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
	if allocs := testing.AllocsPerRun(20, func() {
		p.sky(fxClear, mid, p.dst.Rect, image.Rectangle{})
	}); allocs != 0 {
		t.Errorf("clear day birds allocated %.1f times per frame, want 0", allocs)
	}
}

// Clear-night stars twinkle deterministically, a shooting star appears rarely, and frames allocate nothing.
func TestCalmSkyStars(t *testing.T) {
	base := time.Date(2026, 9, 25, 23, 0, 0, 0, time.UTC)
	frame := func(when time.Time) *image.RGBA {
		p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
		p.sky(fxClearNight, when, p.dst.Rect, image.Rectangle{})
		return p.dst
	}
	blank := image.NewRGBA(image.Rect(0, 0, 960, 480))
	a, a2, b := frame(base), frame(base), frame(base.Add(500*time.Millisecond))
	if bytes.Equal(a.Pix, blank.Pix) {
		t.Error("clear night drew no stars")
	}
	if !bytes.Equal(a.Pix, a2.Pix) {
		t.Error("clear night stars are not deterministic at the same time")
	}
	if bytes.Equal(a.Pix, b.Pix) {
		t.Error("clear night stars did not twinkle between frames")
	}

	// Scan six minutes in quarter-second steps: a shooting star is rare and lasts about a second.
	const steps = 6 * 60 * 4
	hits := 0
	var meteorAt time.Time
	for i := range steps {
		when := base.Add(time.Duration(i) * 250 * time.Millisecond)
		if _, _, ok := shootingStarAt(float64(when.UnixMilli()) / 1000); ok {
			hits++
			if meteorAt.IsZero() {
				meteorAt = when.Add(250 * time.Millisecond)
			}
		}
	}
	if hits == 0 || hits > steps/40 {
		t.Fatalf("shooting star hit %d of %d quarter-seconds, want rare", hits, steps)
	}

	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 960, 480)), w: 960, h: 480}
	if allocs := testing.AllocsPerRun(20, func() {
		p.sky(fxClearNight, meteorAt, p.dst.Rect, image.Rectangle{})
	}); allocs != 0 {
		t.Errorf("clear night stars allocated %.1f times per frame, want 0", allocs)
	}
}

// Sunrise and sunset tint peaks at rise and set, stays off at midday and midnight, and stays off
// when weather animation is off or active precipitation covers the sky.
func TestCalmSkySunriseSunsetTint(t *testing.T) {
	day := func(h, m int) time.Time {
		return time.Date(2026, 9, 25, h, m, 0, 0, time.Local)
	}
	rise, set := day(6, 30), day(19, 45)

	colRise, wRise := skySunTint(rise, rise, set, true, fxClear)
	if colRise != fxDawnColor || wRise < 0.99 {
		t.Errorf("at sunrise: color %v weight %v, want dawn at ~1", colRise, wRise)
	}
	colSet, wSet := skySunTint(set, rise, set, true, fxClearNight)
	if colSet != fxDuskColor || wSet < 0.99 {
		t.Errorf("at sunset: color %v weight %v, want dusk at ~1", colSet, wSet)
	}
	if _, w := skySunTint(day(13, 0), rise, set, true, fxClear); w != 0 {
		t.Errorf("at midday: weight %v, want 0", w)
	}
	if _, w := skySunTint(day(0, 0), rise, set, true, fxClearNight); w != 0 {
		t.Errorf("at midnight: weight %v, want 0", w)
	}
	if _, w := skySunTint(rise, rise, set, true, fxCloudy); w <= 0 || w >= wRise {
		t.Errorf("cloudy at sunrise: weight %v, want between 0 and %v", w, wRise)
	}
	for _, fx := range []skyFx{fxNone, fxRain, fxStorm} {
		if _, w := skySunTint(rise, rise, set, true, fx); w != 0 {
			t.Errorf("fx %d at sunrise: weight %v, want 0", fx, w)
		}
	}

	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 320, 200)), w: 320, h: 200}
	fill := color.RGBA{20, 20, 24, 255}
	for i := 0; i < len(p.dst.Pix); i += 4 {
		p.dst.Pix[i], p.dst.Pix[i+1], p.dst.Pix[i+2], p.dst.Pix[i+3] = fill.R, fill.G, fill.B, 255
	}
	p.skyTint(p.dst.Rect, colRise, wRise)
	top := p.dst.RGBAAt(10, 5)
	bot := p.dst.RGBAAt(10, 195)
	if top.R <= fill.R || top.R <= top.B {
		t.Errorf("top pixel after sunrise tint = %v, want warmer than %v", top, fill)
	}
	if top.R <= bot.R {
		t.Errorf("top pixel %v not warmer than bottom pixel %v", top, bot)
	}
	if allocs := testing.AllocsPerRun(20, func() {
		p.skyTint(p.dst.Rect, colRise, wRise)
	}); allocs != 0 {
		t.Errorf("skyTint allocated %.1f times per call, want 0", allocs)
	}
}

// What a frame of each sky costs to draw, on the largest panel.
func BenchmarkSky(b *testing.B) {
	p := &paint{dst: image.NewRGBA(image.Rect(0, 0, 1280, 800)), w: 1280, h: 800, sNum: 4, sDen: 3}
	names := []string{"", "rain", "pour", "snow", "sleet", "hail", "storm", "fog", "wind", "clear", "clear-night", "cloudy"}
	for _, fx := range []skyFx{fxRain, fxPour, fxSnow, fxStorm, fxFog, fxClear, fxClearNight} {
		b.Run(names[fx], func(b *testing.B) {
			at := time.Now()
			for i := 0; b.Loop(); i++ {
				p.sky(fx, at.Add(time.Duration(i)*fxFrame), p.dst.Rect, image.Rect(560, 90, 630, 530))
			}
		})
	}
}
