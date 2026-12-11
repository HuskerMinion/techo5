//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// The clock wanders a pixel a minute at most, never past its reach, through every place in between, and
// on through midnight without a jump (#560).
func TestClockDrift(t *testing.T) {
	for _, reach := range []int{driftAcross, driftDown} {
		seen := map[int]bool{}
		prev := sway(0, reach)
		if prev != 0 {
			t.Errorf("reach %d: starts at %d, not its place", reach, prev)
		}
		for m := 1; m <= 24*60; m++ {
			v := sway(m%(24*60), reach)
			if d := v - prev; d > 1 || d < -1 {
				t.Fatalf("reach %d: jumps %d at minute %d", reach, d, m)
			}
			if v > reach || v < -reach {
				t.Fatalf("reach %d: %d at minute %d", reach, v, m)
			}
			seen[v] = true
			prev = v
		}
		if len(seen) != 2*reach+1 {
			t.Errorf("reach %d: visits %d places, want %d", reach, len(seen), 2*reach+1)
		}
	}
	if sway(7, 0) != 0 {
		t.Error("no reach still moves")
	}

	// The same time of day is the same place, whatever the day: previews stay the same frame.
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, 960, 480)))
	a := r.clockDrift(time.Date(2026, 3, 1, 10, 42, 0, 0, time.UTC))
	b := r.clockDrift(time.Date(2026, 11, 9, 10, 42, 59, 0, time.UTC))
	if a != b {
		t.Errorf("10:42 on two days: %v and %v", a, b)
	}
	// Down only, so the digits never stand higher than the room they were sized for.
	day := time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	for m := range 24 * 60 {
		d := r.clockDrift(day.Add(time.Duration(m) * time.Minute))
		if d.Y < 0 || d.Y > r.s(driftDown) || d.X < -r.s(driftAcross) || d.X > r.s(driftAcross) {
			t.Fatalf("minute %d: %v", m, d)
		}
	}
}

// isolateDriftTest swaps in a temporary settings store and snapshots every package global the drift
// tests touch, restoring the previous store and globals verbatim when the test ends so preview tests
// that run afterward see the exact same package state.
func isolateDriftTest(t *testing.T) {
	t.Helper()
	restoreConfig := config.UseWithRestore(filepath.Join(t.TempDir(), "state.json"))
	oldSkin := skinPreview
	oldWalnut, oldAmber, oldCream, oldDim, oldEmber := walnut, amber, cream, dim, ember
	oldClock24, oldNoAMPM := clock24.Load(), noAMPM.Load()
	skinPreview = ""
	clock24.Store(false)
	noAMPM.Store(false)
	applyTheme(current())
	t.Cleanup(func() {
		skinPreview = oldSkin
		walnut, amber, cream, dim, ember = oldWalnut, oldAmber, oldCream, oldDim, oldEmber
		clock24.Store(oldClock24)
		noAMPM.Store(oldNoAMPM)
		restoreConfig()
	})
}

// The weather corner on the clock screen wanders along clockDrift with the clock, in both top corners
// and in both the classic face and styled clocks, so no static weather icon or temperature sits on the
// same pixels for hours (#892).
func TestWeatherCornerDriftsWithClock(t *testing.T) {
	isolateDriftTest(t)
	if err := config.Set().Screen().TextSize(100); err != nil {
		t.Fatal(err)
	}

	day := time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC)
	sky := home.Weather{Condition: "sunny", Temp: "72°"}

	// Over the full two-hour cycle on the Show 5, the weather corner follows clockDrift minute by
	// minute, visits the full horizontal and vertical range, and never jumps more than a pixel.
	for _, pos := range weatherPositions {
		if err := config.Set().Screen().WeatherPosition(pos.value); err != nil {
			t.Fatal(err)
		}
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.draw(scene{now: day, phase: "idle", weather: sky})
		base := r.weatherAt
		if base.Empty() {
			t.Fatalf("%s: weather corner was not drawn at 00:00", pos.label)
		}
		seenX, seenY := map[int]bool{}, map[int]bool{}
		prev := base.Min
		for m := range 120 {
			at := day.Add(time.Duration(m) * time.Minute)
			r.draw(scene{now: at, phase: "idle", weather: sky})
			drift := r.clockDrift(at)
			if want := base.Add(drift); r.weatherAt != want {
				t.Fatalf("%s minute %d: weatherAt is %v, want %v (drift %v)", pos.label, m, r.weatherAt, want, drift)
			}
			if m > 0 {
				dx, dy := r.weatherAt.Min.X-prev.X, r.weatherAt.Min.Y-prev.Y
				if dx < -1 || dx > 1 || dy < -1 || dy > 1 {
					t.Fatalf("%s minute %d: jumped (%d, %d)", pos.label, m, dx, dy)
				}
			}
			seenX[r.weatherAt.Min.X-base.Min.X] = true
			seenY[r.weatherAt.Min.Y-base.Min.Y] = true
			prev = r.weatherAt.Min
		}
		if len(seenX) != 2*driftAcross+1 || len(seenY) != driftDown+1 {
			t.Errorf("%s: visited %d X and %d Y places, want %d and %d", pos.label, len(seenX), len(seenY), 2*driftAcross+1, driftDown+1)
		}
	}

	// The drawn icon and text pixels themselves move by clockDrift on every Show panel size, on both
	// the classic clock and a styled clock, in both top corners.
	panels := []struct {
		name       string
		wide, high int
	}{
		{"show5", showWide, showHigh},
		{"show8", show8Wide, show8High},
		{"skylight", skylightWide, skylightHigh},
		{"2560x1600", 2560, 1600},
		{"portrait", 800, 1280},
	}
	for _, st := range []string{styleClassic, styleBig} {
		if err := config.Set().Screen().ClockStyle(st); err != nil {
			t.Fatal(err)
		}
		for _, pos := range weatherPositions {
			if err := config.Set().Screen().WeatherPosition(pos.value); err != nil {
				t.Fatal(err)
			}
			for _, panel := range panels {
				img0 := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
				r0 := newRenderer(img0)
				r0.draw(scene{now: day, phase: "idle", weather: sky})
				w0 := r0.weatherAt.Inset(r0.s(14))
				if w0.Empty() {
					t.Fatalf("%s %s %s: no weather drawn at 00:00", panel.name, st, pos.label)
				}
				for _, m := range []int{10, 30, 69} {
					at := day.Add(time.Duration(m) * time.Minute)
					img1 := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
					r1 := newRenderer(img1)
					r1.draw(scene{now: at, phase: "idle", weather: sky})
					drift := r1.clockDrift(at)
					if drift == (image.Point{}) {
						t.Fatalf("%s minute %d: expected non-zero drift", panel.name, m)
					}
					if want := r0.weatherAt.Add(drift); r1.weatherAt != want {
						t.Fatalf("%s %s %s minute %d: weatherAt %v, want %v", panel.name, st, pos.label, m, r1.weatherAt, want)
					}
					ink := 0
					for y := w0.Min.Y; y < w0.Max.Y; y++ {
						for x := w0.Min.X; x < w0.Max.X; x++ {
							c0 := img0.RGBAAt(x, y)
							if c0 != walnut {
								ink++
							}
							if c1 := img1.RGBAAt(x+drift.X, y+drift.Y); c1 != c0 {
								t.Fatalf("%s %s %s minute %d: pixel (%d,%d) moved by %v is %v, want %v",
									panel.name, st, pos.label, m, x, y, drift, c1, c0)
							}
						}
					}
					if ink == 0 {
						t.Fatalf("%s %s %s: weather corner drew no ink", panel.name, st, pos.label)
					}
				}
			}
		}
	}
}

// At every reachable extreme of clockDrift and on every Show screen size the layout supports, the
// drifted weather corner stays inside the screen and clear of the clock, the header pill, the alert
// badge, the Corner timer, the HAL 9000 eye and the LCARS frame (#892).
func TestWeatherCornerClearsAtEveryDriftAndPanel(t *testing.T) {
	isolateDriftTest(t)
	if err := config.Set().Screen().TextSize(100); err != nil {
		t.Fatal(err)
	}

	panels := []struct {
		name       string
		wide, high int
	}{
		{"show5", showWide, showHigh},
		{"show8", show8Wide, show8High},
		{"skylight", skylightWide, skylightHigh},
		{"1366x768", 1366, 768},
		{"2560x1600", 2560, 1600},
		{"portrait", 800, 1280},
	}
	// Reachable extremes of the two-hour cycle: (0,0), (+9,3), (+10,2), (-10,0), (-9,3), (-10,2), (+10,0).
	minutes := []int{0, 9, 10, 30, 69, 70, 90}
	day := time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC)
	sky := home.Weather{Condition: "partlycloudy", Temp: "72°"}
	wind := home.Alert{ID: "a", Event: "Wind Advisory", Severity: "Moderate", Color: home.AlertColor("Wind Advisory", ""), Here: true, Ends: day.Add(3 * time.Hour)}
	running := []timer.Countdown{{Name: "Pasta", Left: 4*time.Minute + 32*time.Second, Total: 10 * time.Minute, Active: true}}

	for _, panel := range panels {
		bounds := image.Rect(0, 0, panel.wide, panel.high)
		skinPreview = ""
		applyTheme(current())
		if err := config.Set().Screen().ClockStyle(styleClassic); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Screen().TimerStyle(timerCorner); err != nil {
			t.Fatal(err)
		}

		// Top-left with muted header pill, alert badge and Corner timer.
		if err := config.Set().Screen().WeatherPosition(""); err != nil {
			t.Fatal(err)
		}
		for _, m := range minutes {
			at := day.Add(time.Duration(m) * time.Minute)
			s := scene{now: at, phase: "idle", weather: sky, muted: true,
				alerts: home.AlertView{Here: []home.Alert{wind}}, timers: running}
			r := newRenderer(image.NewRGBA(bounds))
			r.draw(s)
			drawn := r.weatherAt.Inset(r.s(14))
			drift := r.clockDrift(at)
			pill := r.headerPillAt(s)
			badge := r.alertBadgeAt()
			tmr := r.timersAt.Inset(r.s(10))
			if drawn.Empty() || !r.weatherAt.In(bounds) {
				t.Fatalf("%s top-left m=%d: weather %v out of %v", panel.name, m, r.weatherAt, bounds)
			}
			if drawn.Max.X > panel.wide/2 {
				t.Errorf("%s top-left m=%d: weather %v crosses screen center %d", panel.name, m, drawn, panel.wide/2)
			}
			if drawn.Min.Y < pill.Max.Y {
				t.Errorf("%s top-left m=%d: weather %v touches header pill %v", panel.name, m, drawn, pill)
			}
			if drawn.Max.Y >= r.clockRoof(s)+drift.Y || drawn.Max.Y >= r.s(84)+drift.Y || drawn.Max.Y >= r.s(84) {
				t.Errorf("%s top-left m=%d: weather %v reaches clock roof %d or style top %d", panel.name, m, drawn, r.clockRoof(s)+drift.Y, r.s(84)+drift.Y)
			}
			if drawn.Overlaps(badge) || drawn.Overlaps(tmr) {
				t.Errorf("%s top-left m=%d: weather %v overlaps badge %v or timer %v", panel.name, m, drawn, badge, tmr)
			}
		}

		// Top-right with alert badge + Corner timer, and with muted header pill + Corner timer.
		if err := config.Set().Screen().WeatherPosition("top-right"); err != nil {
			t.Fatal(err)
		}
		mutedWidth := 0
		for _, m := range minutes {
			at := day.Add(time.Duration(m) * time.Minute)

			sAlert := scene{now: at, phase: "idle", weather: sky,
				alerts: home.AlertView{Here: []home.Alert{wind}}, timers: running}
			r := newRenderer(image.NewRGBA(bounds))
			r.draw(sAlert)
			drawn := r.weatherAt.Inset(r.s(14))
			badge := r.alertBadgeAt()
			tmr := r.timersAt.Inset(r.s(10))
			if drawn.Empty() || badge.Empty() || tmr.Empty() || !r.weatherAt.In(bounds) || !badge.In(bounds) || !tmr.In(bounds) {
				t.Fatalf("%s top-right alert m=%d: weather %v, badge %v, timer %v out of %v", panel.name, m, r.weatherAt, badge, tmr, bounds)
			}
			if drawn.Min.X < panel.wide/2 || badge.Min.X < panel.wide/2 {
				t.Errorf("%s top-right alert m=%d: weather %v or badge %v crossed center %d", panel.name, m, drawn, badge, panel.wide/2)
			}
			if drawn.Overlaps(badge) || drawn.Overlaps(tmr) || badge.Overlaps(tmr) {
				t.Errorf("%s top-right alert m=%d: weather %v, badge %v, timer %v overlap", panel.name, m, drawn, badge, tmr)
			}

			sMuted := scene{now: at, phase: "idle", weather: sky, muted: true, timers: running}
			r = newRenderer(image.NewRGBA(bounds))
			r.draw(sMuted)
			drawn = r.weatherAt.Inset(r.s(14))
			pill := r.headerPillAt(sMuted)
			tmr = r.timersAt.Inset(r.s(10))
			if drawn.Empty() || pill.Empty() || tmr.Empty() || !r.weatherAt.In(bounds) || !tmr.In(bounds) {
				t.Fatalf("%s top-right muted m=%d: weather %v, pill %v, timer %v", panel.name, m, r.weatherAt, pill, tmr)
			}
			if drawn.Min.X < r.micPillRight(sMuted) || drawn.Overlaps(pill) {
				t.Errorf("%s top-right muted m=%d: weather %v runs under pill %v (right %d)", panel.name, m, drawn, pill, r.micPillRight(sMuted))
			}
			if drawn.Overlaps(tmr) {
				t.Errorf("%s top-right muted m=%d: weather %v overlaps Corner timer %v", panel.name, m, drawn, tmr)
			}
			if mutedWidth == 0 {
				mutedWidth = drawn.Dx()
			} else if drawn.Dx() != mutedWidth {
				t.Errorf("%s top-right muted m=%d: weather width changed from %d to %d across drift", panel.name, m, mutedWidth, drawn.Dx())
			}
		}

		// Top-right with the HAL 9000 skin's eye and Corner timer.
		skinPreview = skinHAL
		applyTheme(current())
		for _, m := range minutes {
			at := day.Add(time.Duration(m) * time.Minute)
			s := scene{now: at, phase: "idle", weather: sky, timers: running}
			r := newRenderer(image.NewRGBA(bounds))
			r.draw(s)
			drawn := r.weatherAt.Inset(r.s(14))
			eye := r.halEyeAt(s)
			tmr := r.timersAt.Inset(r.s(10))
			if eye.Empty() || drawn.Empty() || !r.weatherAt.In(bounds) {
				t.Fatalf("%s HAL m=%d: weather %v, eye %v", panel.name, m, r.weatherAt, eye)
			}
			if drawn.Max.X >= eye.Min.X || drawn.Overlaps(eye) || drawn.Overlaps(tmr) {
				t.Errorf("%s HAL m=%d: weather %v overlaps eye %v or timer %v", panel.name, m, drawn, eye, tmr)
			}
		}

		// Both corners with the LCARS skin's frame and Corner timer.
		skinPreview = skinLCARS
		applyTheme(current())
		for _, pos := range weatherPositions {
			if err := config.Set().Screen().WeatherPosition(pos.value); err != nil {
				t.Fatal(err)
			}
			for _, m := range minutes {
				at := day.Add(time.Duration(m) * time.Minute)
				s := scene{now: at, phase: "idle", weather: sky, timers: running}
				r := newRenderer(image.NewRGBA(bounds))
				r.draw(s)
				drawn := r.weatherAt.Inset(r.s(14))
				tmr := r.timersAt.Inset(r.s(10))
				barBot := r.s(lcarsEdge) + r.s(lcarsBarH)
				armRight := r.s(lcarsEdge) + r.s(22)
				if drawn.Empty() || !r.weatherAt.In(bounds) {
					t.Fatalf("%s LCARS %s m=%d: weather %v out of %v", panel.name, pos.label, m, r.weatherAt, bounds)
				}
				if drawn.Min.Y < barBot || drawn.Min.X < armRight || drawn.Overlaps(tmr) {
					t.Errorf("%s LCARS %s m=%d: weather %v reaches bar (%d), arm (%d) or timer %v",
						panel.name, pos.label, m, drawn, barBot, armRight, tmr)
				}
			}
		}

		// Big timer with weather in both corners.
		skinPreview = ""
		applyTheme(current())
		if err := config.Set().Screen().TimerStyle(timerBig); err != nil {
			t.Fatal(err)
		}
		for _, pos := range weatherPositions {
			if err := config.Set().Screen().WeatherPosition(pos.value); err != nil {
				t.Fatal(err)
			}
			for _, m := range minutes {
				at := day.Add(time.Duration(m) * time.Minute)
				s := scene{now: at, phase: "idle", weather: sky, timers: running}
				r := newRenderer(image.NewRGBA(bounds))
				r.draw(s)
				drawn := r.weatherAt.Inset(r.s(14))
				if drawn.Empty() || !r.weatherAt.In(bounds) || drawn.Max.Y >= r.s(84) {
					t.Errorf("%s big timer %s m=%d: weather %v reaches big timer box %d or leaves %v",
						panel.name, pos.label, m, drawn, r.s(84), bounds)
				}
			}
		}
	}
}

// With the weather at the top right, whether the alert badge sits beside the weather or drops under
// it stays constant across the entire two-hour drift cycle instead of flipping as the drift moves.
func TestAlertBadgeLayoutStableAcrossDrift(t *testing.T) {
	isolateDriftTest(t)
	if err := config.Set().Screen().TextSize(100); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().WeatherPosition("top-right"); err != nil {
		t.Fatal(err)
	}

	day := time.Date(2026, 9, 16, 0, 0, 0, 0, time.UTC)
	bounds := image.Rect(0, 0, showWide, showHigh)
	sky := home.Weather{Condition: "partlycloudy", Temp: "102°"}
	wind := home.Alert{ID: "a", Event: "Wind Advisory", Severity: "Moderate", Color: home.AlertColor("Wind Advisory", ""), Here: true, Ends: day.Add(3 * time.Hour)}
	flood := home.Alert{ID: "b", Event: "Flood Watch", Severity: "Moderate", Color: home.AlertColor("Flood Watch", ""), Here: true, Ends: day.Add(3 * time.Hour)}

	for _, tc := range []struct {
		name   string
		muted  bool
		alerts []home.Alert
	}{
		{"unmuted single alert", false, []home.Alert{wind}},
		{"muted single alert", true, []home.Alert{wind}},
		{"muted two alerts", true, []home.Alert{wind, flood}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := newRenderer(image.NewRGBA(bounds))
			var wantBeside bool
			for m := range 120 {
				at := day.Add(time.Duration(m) * time.Minute)
				s := scene{now: at, phase: "idle", weather: sky, muted: tc.muted,
					alerts: home.AlertView{Here: tc.alerts}}
				r.draw(s)
				badge := r.alertBadgeAt()
				drawn := r.weatherAt.Inset(r.s(14))
				if badge.Empty() || drawn.Empty() {
					t.Fatalf("m=%d: badge %v or weather %v empty", m, badge, drawn)
				}
				beside := badge.Min.Y == r.badgeTop()
				if m == 0 {
					wantBeside = beside
				} else if beside != wantBeside {
					t.Fatalf("m=%d: alert badge flipped layout (beside=%v, want %v; badge=%v weather=%v)",
						m, beside, wantBeside, badge, drawn)
				}
				if drawn.Overlaps(badge) {
					t.Errorf("m=%d: weather %v overlaps badge %v", m, drawn, badge)
				}
			}
		})
	}
}
