//go:build !dot && !spot

package display

import (
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
	esphome "github.com/ygelfand/go-esphome-device"
)

func dashTimerList(n int) []timer.Countdown {
	return []timer.Countdown{
		{Name: "Pasta", Total: 10 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
		{Name: "Roast chicken in the big oven on the bottom rack", Total: 90 * time.Minute, Left: 48 * time.Minute, Active: true},
		{Name: "", Total: 20 * time.Minute, Left: 15 * time.Minute, Active: true},
	}[:n]
}

func dashStreamed(at time.Time) scene {
	return scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed, dash: dashboard.View{Ready: true}}
}

// dashTessera is a Tessera page with a tile in every slot, and a second page for its dots.
func dashTessera(at time.Time, cols, rows int) scene {
	l := &tessera.Layout{Rev: "0123456789abcdef", Pages: []tessera.Page{
		{P: 0, Title: "Home", Items: json.RawMessage("[]")}, {P: 1, Title: "Upstairs", Items: json.RawMessage("[]")},
	}}
	for i := range cols*rows + 1 {
		l.Tiles = append(l.Tiles, tessera.Tile{I: i, Slot: &i, Entity: fmt.Sprintf("switch.s%d", i), Name: "Lamp", State: "on",
			A: json.RawMessage("{}"), O: json.RawMessage("{}")})
	}
	l.Begin = tessera.Begin{Pages: 2, Tiles: len(l.Tiles)}
	return scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardTessera, tessera: tessera.Place(l, cols, rows), tessOn: true}
}

// timerSave writes a picture when SHOW_PREVIEW names a directory.
func timerSave(t *testing.T, name string, img *image.RGBA) {
	t.Helper()
	dir := os.Getenv("SHOW_PREVIEW")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, img); err != nil {
		t.Fatal(err)
	}
}

// dashTimerScenes is the dashboard in each of its modes.
func dashTimerScenes(at time.Time, w, h int) map[string]scene {
	cols, rows := 4, 3
	if h > w {
		cols, rows = 3, 5
	}
	return map[string]scene{
		"streamed": dashStreamed(at),
		"drawn":    {now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: fourControls()},
		"tessera":  dashTessera(at, cols, rows),
	}
}

// A running timer is over the dashboard in every mode, at the bottom right and on the screen, and only
// there: nothing else of the page changes. No timer, a paused one or one at zero leaves the page alone.
func TestARunningTimerIsOverTheDashboard(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	streamedPicture(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, panel := range showPanels() {
		for mode, base := range dashTimerScenes(at, panel.wide, panel.high) {
			frame := func(s scene) *renderer {
				r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
				r.draw(s)
				return r
			}
			plain := frame(base)
			for n := 1; n <= 3; n++ {
				t.Run(fmt.Sprintf("%s/%s/%d", panel.name, mode, n), func(t *testing.T) {
					s := base
					s.timers = dashTimerList(n)
					r := frame(s)
					plan := r.planDashTimers(s, r.h)
					if len(plan.chips) == 0 || len(plan.chips) > n || plan.chips[0].left == "" {
						t.Fatalf("plan %+v, want 1 to %d chips, the soonest first, with their times", plan, n)
					}
					if more := !plan.moreBox.Empty(); more != (len(plan.chips) < n) {
						t.Errorf("a +N more: %v with %d chips of %d timers", more, len(plan.chips), n)
					}
					for i, c := range plan.chips {
						if i > 0 && c.box.Min.X < plan.chips[i-1].box.Max.X {
							t.Errorf("chip %d is on the one before", i)
						}
						if c.left == "" || !c.box.In(plan.bounds) {
							t.Errorf("chip %d has no time or is outside the bounds %v", i, plan.bounds)
						}
						if !plan.moreBox.Empty() && plan.moreBox.Overlaps(c.box) {
							t.Errorf("the +N more is on chip %d", i)
						}
					}
					box, differs := diffBox(r, plain)
					if !differs {
						t.Fatal("nothing of the timer is drawn")
					}
					if !box.In(plan.bounds.Inset(-r.s(2))) {
						t.Errorf("drawn over %v, outside the chip's %v", box, plan.bounds)
					}
					if !plan.bounds.In(image.Rect(r.w/3, r.h/2, r.w, r.h)) {
						t.Errorf("the chip %v is not at the bottom right of %dx%d", plan.bounds, r.w, r.h)
					}
					if at := plan.bounds.Min.Add(plan.bounds.Size().Div(2)); !r.timersTapped(at) {
						t.Error("the chip takes no tap")
					}
				})
			}
			for name, tm := range map[string]timer.Countdown{
				"paused": {Name: "Pasta", Total: time.Hour, Left: time.Minute},
				"zero":   {Name: "Pasta", Total: time.Hour, Active: true},
			} {
				s := base
				s.timers = []timer.Countdown{tm}
				r := frame(s)
				if box, differs := diffBox(r, plain); differs || !r.timersAt.Empty() {
					t.Errorf("%s %s, %s: drawn at %v, tap at %v", panel.name, mode, name, box, r.timersAt)
				}
			}
		}
	}
}

// The chip is clear of the "not live" chip and of the line that says what went wrong, and is not there
// with something else in its corner: a sheet, the volume, an announcement's strip, the apps.
func TestTheDashboardTimerKeepsOutOfTheWay(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	streamedPicture(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, panel := range showPanels() {
		frame := func(s scene) *renderer {
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
			r.draw(s)
			return r
		}
		s := dashStreamed(at)
		s.dash = dashboard.View{Ready: true, Lost: at.Add(-time.Minute), Problem: "no answer"}
		said := frame(s)
		live := frame(dashStreamed(at))
		under, _ := diffBox(said, live) // what the page says at its foot
		s.timers = dashTimerList(2)
		with := frame(s)
		if with.timersAt.Empty() {
			t.Fatalf("%s: no chip over a page that lost its connection", panel.name)
		}
		if box, _ := diffBox(with, said); box.Overlaps(under) {
			t.Errorf("%s: the chip %v is over what the page says at %v", panel.name, box, under)
		}
		base := dashTimerScenes(at, panel.wide, panel.high)["drawn"]
		base.timers = dashTimerList(2)
		for name, change := range map[string]func(*scene){
			"volume":       func(s *scene) { s.showVolume = true },
			"recording":    func(s *scene) { s.announceRecording = true },
			"announcement": func(s *scene) { s.showAnnouncement = true },
			"apps":         func(s *scene) { s.appsPop = true },
			"sheet":        func(s *scene) { s.dashColor = &dashboard.LightColor{} },
		} {
			s := base
			change(&s)
			if r := frame(s); !r.timersAt.Empty() {
				t.Errorf("%s: with the %s up the chip still takes taps at %v", panel.name, name, r.timersAt)
			}
		}
	}
}

// However long the first timer's name, the chip stays right of a Tessera page's arrows and shows its time.
func TestALongTimerNameStaysClearOfThePageArrows(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	for _, panel := range showPanels() {
		for _, n := range []int{1, 3} {
			s := scene{now: time.Now(), timers: dashTimerList(3)[:n]}
			s.timers[0].Name = "Roast chicken in the big oven on the bottom rack"
			s.timers[0].Left = time.Hour + 5*time.Minute
			r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
			plan := r.planDashTimers(s, r.h)
			if len(plan.chips) == 0 || plan.chips[0].left == "" {
				t.Fatalf("%s: no chip", panel.name)
			}
			if least := r.w * dashTimersFrom / 100; plan.bounds.Min.X < least {
				t.Errorf("%s, %d timers: the chip starts at %d, over the arrows that end before %d", panel.name, n, plan.bounds.Min.X, least)
			}
		}
	}
}

// A tap on the chip opens Alarms & Timers, and so does a slow press on it; neither reaches the page.
// A press that starts on the chip and lifts elsewhere does nothing.
func TestATapOnTheDashboardTimerOpensTheTimers(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Screen().Welcomed(true); err != nil {
		t.Fatal(err)
	}
	streamedPicture(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, mode := range []config.DashboardMode{config.DashboardStreamed, config.DashboardDrawn} {
		if err := config.Set().Dashboard().Mode(mode); err != nil {
			t.Fatal(err)
		}
		for name, tc := range map[string]struct {
			opens bool
			does  func(d *Display, p image.Point)
		}{
			"tap": {true, func(d *Display, p image.Point) { d.gesture(touch.Gesture{Kind: touch.Tap, X: p.X, Y: p.Y}) }},
			"slow press": {true, func(d *Display, p image.Point) {
				d.gesture(touch.Gesture{Kind: touch.Hold, X: p.X, Y: p.Y})
				d.gesture(touch.Gesture{Kind: touch.Release, X: p.X + 2, Y: p.Y})
			}},
			"slid off": {false, func(d *Display, p image.Point) {
				d.gesture(touch.Gesture{Kind: touch.Hold, X: p.X, Y: p.Y, Moved: true})
				d.gesture(touch.Gesture{Kind: touch.Drag, X: p.X, Y: p.Y - 100})
				d.gesture(touch.Gesture{Kind: touch.Release, X: p.X, Y: p.Y - 200})
			}},
		} {
			d := &Display{
				poke: make(chan struct{}, 1), view: voice.State{Phase: "idle"},
				light: &esphome.Light{Base: esphome.Base{ObjectID: "screen", Name: "Screen"},
					SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness}},
				on: true, ceiling: 60,
			}
			d.r = newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
			d.dash, d.dashShowing = true, true
			for _, s := range dashTimerScenes(at, show8Wide, show8High) {
				if s.dashMode == mode {
					s.timers = dashTimerList(1)
					d.r.draw(s)
				}
			}
			b := d.r.timersAt
			tc.does(d, b.Min.Add(b.Size().Div(2)))
			d.mu.Lock()
			opened, cat, drag := d.sheet, d.cat, d.dashDrag
			d.mu.Unlock()
			if want, _ := catByName("alarms"); opened != tc.opens || opened && cat != want {
				t.Errorf("%v, %s: sheet %v (%v), want %v", mode, name, opened, cat, tc.opens)
			}
			if drag.down {
				t.Errorf("%v, %s: the finger reached the page under the chip", mode, name)
			}
		}
	}
}

// Pictures for a look: SHOW_PREVIEW names a directory.
func TestDashboardTimerPreviews(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	streamedPicture(t)
	previewFont(t)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	sizes := [][2]int{{showWide, showHigh}, {show8Wide, show8High}, {skylightWide, skylightHigh}, {800, 1280}}
	for _, size := range sizes {
		for mode, s := range dashTimerScenes(at, size[0], size[1]) {
			for _, n := range []int{1, 2} {
				s.timers = dashTimerList(3)[2-n:]
				if n == 1 {
					s.timers = dashTimerList(1)
				}
				img := image.NewRGBA(image.Rect(0, 0, size[0], size[1]))
				r := newRenderer(img)
				r.draw(s)
				if r.timersAt.Empty() {
					t.Errorf("%v %s: no chip", size, mode)
				}
				timerSave(t, strings.ToLower(fmt.Sprintf("dash-timer-%dx%d-%s-%d", size[0], size[1], mode, n)), img)
			}
		}
	}
	s := dashTimerScenes(at, showWide, showHigh)["streamed"]
	s.timers, s.nightDim = dashTimerList(2), true
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	newRenderer(img).draw(s)
	timerSave(t, "dash-timer-night", img)
}
