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

// Calm skies pace at slowFxFrame for clouds and twinkling stars, speed up to calmFxFrame for
// passing clear-day flocks and fxFrame for shooting stars, and slow to once a second on a quiet
// clear day.
func TestCalmSkyPacing(t *testing.T) {
	if calmFxFrame < artFxFrame {
		t.Fatalf("calmFxFrame (%v) is faster than artFxFrame (%v)", calmFxFrame, artFxFrame)
	}
	if slowFxFrame < calmFxFrame {
		t.Fatalf("slowFxFrame (%v) is faster than calmFxFrame (%v)", slowFxFrame, calmFxFrame)
	}
	base := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	if got := fxPace(fxNone, base); got != 0 {
		t.Errorf("fxPace(fxNone) = %v, want 0", got)
	}
	if got := fxPace(fxRain, base); got != fxFrame {
		t.Errorf("fxPace(fxRain) = %v, want %v", got, fxFrame)
	}
	if got := fxPace(fxCloudy, base); got != slowFxFrame {
		t.Errorf("fxPace(fxCloudy) = %v, want %v", got, slowFxFrame)
	}

	var quietBirds, activeBirds time.Time
	for s := range int(birdPeriod) {
		when := base.Add(time.Duration(s) * time.Second)
		secs := float64(when.UnixMilli()) / 1000
		if birdsActive(secs) && activeBirds.IsZero() {
			activeBirds = when
		}
		if !birdsActive(secs) && !birdsActive(secs+1) && quietBirds.IsZero() {
			quietBirds = when
		}
	}
	if activeBirds.IsZero() || quietBirds.IsZero() {
		t.Fatalf("expected both active (%v) and quiet (%v) clear-day times in one window", activeBirds, quietBirds)
	}
	if got := fxPace(fxClear, quietBirds); got != time.Second {
		t.Errorf("fxPace(fxClear, quiet) = %v, want 1s", got)
	}
	if got := fxPace(fxClear, activeBirds); got != calmFxFrame {
		t.Errorf("fxPace(fxClear, active) = %v, want %v", got, calmFxFrame)
	}

	var quietNight, activeMeteor, approachingMeteor time.Time
	for i := range int(meteorPeriod) * 10 {
		when := base.Add(time.Duration(i) * 100 * time.Millisecond)
		secs := float64(when.UnixMilli()) / 1000
		if meteorActive(secs) && activeMeteor.IsZero() {
			activeMeteor = when
		}
		if !meteorActive(secs) && meteorActive(secs+slowFxFrame.Seconds()) && approachingMeteor.IsZero() {
			approachingMeteor = when
		}
		if !meteorActive(secs) && !meteorActive(secs+slowFxFrame.Seconds()) && quietNight.IsZero() {
			quietNight = when
		}
	}
	if activeMeteor.IsZero() || approachingMeteor.IsZero() || quietNight.IsZero() {
		t.Fatalf("expected active (%v), approaching (%v) and quiet (%v) clear-night times", activeMeteor, approachingMeteor, quietNight)
	}
	if got := fxPace(fxClearNight, quietNight); got != slowFxFrame {
		t.Errorf("fxPace(fxClearNight, quiet) = %v, want %v", got, slowFxFrame)
	}
	if got := fxPace(fxClearNight, activeMeteor); got != fxFrame {
		t.Errorf("fxPace(fxClearNight, active) = %v, want %v", got, fxFrame)
	}
	if got := fxPace(fxClearNight, approachingMeteor); got != fxFrame {
		t.Errorf("fxPace(fxClearNight, approaching) = %v, want %v", got, fxFrame)
	}
}

// Clear-day birds appear rarely, glide across over 15 to 25 seconds deterministically, and allocate
// nothing.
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
	if activeSecs == 0 || activeSecs > span/5 {
		t.Fatalf("birds active %d of %d seconds, want rare crossings", activeSecs, span)
	}
	crossingSecs := 0
	for s := 0; s < int(birdMaxDur)+5; s++ {
		if birdsActive(float64(firstActive.Add(time.Duration(s)*time.Second).UnixMilli()) / 1000) {
			crossingSecs++
		}
	}
	if crossingSecs < int(birdMinDur)-1 || crossingSecs > int(birdMaxDur)+1 {
		t.Errorf("first bird crossing lasted %d seconds, want %v..%v", crossingSecs, birdMinDur, birdMaxDur)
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

// Sunrise and sunset tint peaks at rise and set, stays off at midday, midnight and polar day/night
// (known place with no rise/set), falls back to clock times only when the place is unknown, and
// stays off when weather animation is off or active precipitation covers the sky.
func TestCalmSkySunriseSunsetTint(t *testing.T) {
	day := func(h, m int) time.Time {
		return time.Date(2026, 9, 25, h, m, 0, 0, time.Local)
	}
	rise, set := day(6, 30), day(19, 45)

	colRise, wRise := skySunTint(rise, rise, set, true, true, fxClear)
	if colRise != fxDawnColor || wRise < 0.99 {
		t.Errorf("at sunrise: color %v weight %v, want dawn at ~1", colRise, wRise)
	}
	colSet, wSet := skySunTint(set, rise, set, true, true, fxClearNight)
	if colSet != fxDuskColor || wSet < 0.99 {
		t.Errorf("at sunset: color %v weight %v, want dusk at ~1", colSet, wSet)
	}
	if _, w := skySunTint(day(13, 0), rise, set, true, true, fxClear); w != 0 {
		t.Errorf("at midday: weight %v, want 0", w)
	}
	if _, w := skySunTint(day(0, 0), rise, set, true, true, fxClearNight); w != 0 {
		t.Errorf("at midnight: weight %v, want 0", w)
	}
	if _, w := skySunTint(rise, rise, set, true, true, fxCloudy); w <= 0 || w >= wRise {
		t.Errorf("cloudy at sunrise: weight %v, want between 0 and %v", w, wRise)
	}
	for _, fx := range []skyFx{fxNone, fxRain, fxStorm} {
		if _, w := skySunTint(rise, rise, set, true, true, fx); w != 0 {
			t.Errorf("fx %d at sunrise: weight %v, want 0", fx, w)
		}
	}
	// Polar day or night: home's place is known, sun does not rise or set -> no tint.
	if _, w := skySunTint(day(6, 45), time.Time{}, time.Time{}, false, true, fxClear); w != 0 {
		t.Errorf("polar day/night at 06:45: weight %v, want 0", w)
	}
	if _, w := skySunTint(day(19, 15), time.Time{}, time.Time{}, false, true, fxClearNight); w != 0 {
		t.Errorf("polar day/night at 19:15: weight %v, want 0", w)
	}
	// Unknown place: falls back to 06:45 and 19:15 local time.
	if col, w := skySunTint(day(6, 45), time.Time{}, time.Time{}, false, false, fxClear); col != fxDawnColor || w < 0.99 {
		t.Errorf("unknown place at 06:45: color %v weight %v, want dawn at ~1", col, w)
	}
	if col, w := skySunTint(day(19, 15), time.Time{}, time.Time{}, false, false, fxClearNight); col != fxDuskColor || w < 0.99 {
		t.Errorf("unknown place at 19:15: color %v weight %v, want dusk at ~1", col, w)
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

// sunCache reuses sun times within the same minute with zero allocations and refreshes on the next.
func TestSunCacheRefreshesPerMinute(t *testing.T) {
	var c sunCache
	t0 := time.Date(2026, 9, 25, 12, 0, 0, 0, time.UTC)
	c.get(t0)
	first := c.at
	if allocs := testing.AllocsPerRun(20, func() {
		c.get(t0.Add(25 * time.Second))
	}); allocs != 0 {
		t.Errorf("sunCache.get within the same minute allocated %.1f times, want 0", allocs)
	}
	c.get(t0.Add(time.Minute))
	if c.at != first+1 {
		t.Errorf("sunCache.at after one minute = %d, want %d", c.at, first+1)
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

// A moving sky keeps its pace where a frame is quick, and waits as long as a slow frame took, so a big
// screen on slow cores draws at most half the time.
func TestSkyPaceWaitsAsLongAsTheFrameTook(t *testing.T) {
	if got := skyPace(artFxFrame, 30*time.Millisecond); got != artFxFrame {
		t.Errorf("quick frame: %v, want %v", got, artFxFrame)
	}
	if got := skyPace(artFxFrame, 400*time.Millisecond); got != 400*time.Millisecond {
		t.Errorf("slow frame: %v, want 400ms", got)
	}
}
