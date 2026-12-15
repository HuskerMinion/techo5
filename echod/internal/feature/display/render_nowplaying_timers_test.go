//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/firstrun"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

func nowPlayingTimerScene(at time.Time, modern bool, timers ...timer.Countdown) scene {
	return scene{
		now:         at,
		phase:       "idle",
		nowPlaying:  true,
		modernMusic: modern,
		playing:     true,
		weather:     home.Weather{Condition: "partlycloudy", Temp: "72°"},
		radio:       home.Radio{Playing: true, Now: "Music Assistant", Title: "Take It Easy", Artist: "Eagles", Music: true},
		timers:      timers,
	}
}

// Without any running timers (or with only paused or finished timers), Now Playing renders
// identically to a screen with no timers and leaves no timer tap target behind.
func TestNowPlayingWithoutTimersIsUnchanged(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, panel := range []image.Point{{X: showWide, Y: showHigh}, {X: show8Wide, Y: show8High}} {
		for _, modern := range []bool{false, true} {
			base := nowPlayingTimerScene(at, modern)
			plain := newRenderer(image.NewRGBA(image.Rectangle{Max: panel}))
			plain.draw(base)
			if !plain.timersAt.Empty() {
				t.Fatalf("%dx%d modern=%v: timersAt set with no timers: %v", panel.X, panel.Y, modern, plain.timersAt)
			}

			for name, list := range map[string][]timer.Countdown{
				"paused": {{Name: "Pasta", Total: 10 * time.Minute, Left: 5 * time.Minute, Active: false}},
				"zero":   {{Name: "Pasta", Total: 10 * time.Minute, Left: 0, Active: true}},
			} {
				other := newRenderer(image.NewRGBA(image.Rectangle{Max: panel}))
				other.draw(nowPlayingTimerScene(at, modern, list...))
				if box, differs := diffBox(other, plain); differs {
					t.Errorf("%dx%d modern=%v %s: pixels changed over %v", panel.X, panel.Y, modern, name, box)
				}
				if !other.timersAt.Empty() {
					t.Errorf("%dx%d modern=%v %s: timersAt set (%v)", panel.X, panel.Y, modern, name, other.timersAt)
				}
			}
		}
	}
}

// Timer chips sit top-right under the time and date, ordered soonest first with the soonest chip
// slightly larger, and cap with "+N more" so they never overlap the cover, track title, seek bar,
// or bottom controls across Show 5, Show 8, Skylight, and Panel band sizes.
func TestNowPlayingTimerChipsLayoutAndFit(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	panels := []struct {
		name       string
		wide, high int
	}{
		{"show5", showWide, showHigh},
		{"show8", show8Wide, show8High},
		{"skylight", skylightWide, skylightHigh},
		{"panel", 800, 500},
	}

	// Supplied out of order to verify soonest-first sorting.
	fiveTimers := []timer.Countdown{
		{Name: "Roast chicken in the big oven on the bottom rack", Total: 90 * time.Minute, Left: 48 * time.Minute, Active: true},
		{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
		{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
		{Name: "", Total: 20 * time.Minute, Left: 15 * time.Minute, Active: true},
		{Name: "Tea", Total: 0, Left: 35 * time.Minute, Active: true},
	}

	for _, panel := range panels {
		screen := image.Rect(0, 0, panel.wide, panel.high)
		for _, tc := range []struct {
			name    string
			modern  bool
			seekBar bool
			seek    bool
			spoken  bool
		}{
			{"classic", false, false, false, false},
			{"classic-seekbar", false, true, true, false},
			{"classic-spoken", false, false, false, true},
			{"modern", true, true, false, false},
		} {
			for _, count := range []int{1, 2, 3, 5} {
				label := fmt.Sprintf("%s/%s/%d", panel.name, tc.name, count)
				t.Run(label, func(t *testing.T) {
					r := newRenderer(image.NewRGBA(screen))
					s := nowPlayingTimerScene(at, tc.modern, fiveTimers[:count]...)
					s.seek = tc.seek
					s.spoken = tc.spoken
					s.speed = 1.25
					s.libraryWord = "Library"
					if tc.seekBar {
						s.musicPosition = media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}
					}

					plan := r.planNowPlayingTimers(s, tc.modern, !tc.modern && tc.seekBar)
					if len(plan.chips) == 0 {
						t.Fatalf("expected at least one chip, got none")
					}
					if len(plan.chips) > count {
						t.Fatalf("planned %d chips for %d timers", len(plan.chips), count)
					}

					// Soonest first, and primary chip taller than secondary chips.
					for i := 1; i < len(plan.chips); i++ {
						if plan.chips[i-1].timer.Left > plan.chips[i].timer.Left {
							t.Errorf("chips out of order: %v before %v", plan.chips[i-1].timer.Left, plan.chips[i].timer.Left)
						}
					}
					if len(plan.chips) >= 2 && plan.chips[0].box.Dy() <= plan.chips[1].box.Dy() {
						t.Errorf("soonest chip height %d is not larger than secondary chip %d",
							plan.chips[0].box.Dy(), plan.chips[1].box.Dy())
					}

					// Capping produces a "+N more" pill with the exact hidden count.
					hidden := count - len(plan.chips)
					if hidden > 0 {
						if plan.moreBox.Empty() {
							t.Errorf("capped %d timers but moreBox is empty", hidden)
						}
						want := fmt.Sprintf("+%d", hidden)
						if !strings.Contains(plan.moreText, want) {
							t.Errorf("moreText = %q, want it to contain %q", plan.moreText, want)
						}
					} else if !plan.moreBox.Empty() {
						t.Errorf("all %d timers shown, but moreBox is non-empty: %v", count, plan.moreBox)
					}

					// Collect all drawn timer boxes and check containment, separation, and non-overlap.
					boxes := make([]image.Rectangle, 0, len(plan.chips)+1)
					for i, c := range plan.chips {
						if !c.box.In(screen) {
							t.Errorf("chip %d %v is outside screen %v", i, c.box, screen)
						}
						if c.box.Max.X != r.w-r.margin {
							t.Errorf("chip %d Max.X = %d, want right margin %d", i, c.box.Max.X, r.w-r.margin)
						}
						if c.timer.Name == "" && c.name != "" && c.name != tr("timer") {
							t.Errorf("unnamed timer got name %q, want %q", c.name, tr("timer"))
						}
						boxes = append(boxes, c.box)
					}
					if !plan.moreBox.Empty() {
						if !plan.moreBox.In(screen) {
							t.Errorf("moreBox %v is outside screen %v", plan.moreBox, screen)
						}
						boxes = append(boxes, plan.moreBox)
					}
					for i := range boxes {
						for j := i + 1; j < len(boxes); j++ {
							if boxes[i].Overlaps(boxes[j]) {
								t.Errorf("timer boxes overlap: %v and %v", boxes[i], boxes[j])
							}
						}
					}

					// Every chip sits clear below the corner date with the standard gap; on Show 5
					// chips stay full-size and "+N more" always sits on its own row under the last chip.
					dateBase := r.margin + r.s(26) + r.grownForText(r.s(28))
					dateBot := dateBase + r.tiny.Metrics().Descent.Ceil()
					if plan.chips[0].box.Min.Y < dateBot+r.s(8) {
						t.Errorf("chip 0 top %d is too close to corner date bottom %d", plan.chips[0].box.Min.Y, dateBot)
					}
					if panel.name == "show5" {
						if plan.chips[0].box.Dy() < r.s(40) {
							t.Errorf("show5 primary chip height %d < full-size %d", plan.chips[0].box.Dy(), r.s(40))
						}
						if !plan.moreBox.Empty() {
							last := plan.chips[len(plan.chips)-1].box
							if plan.moreBox.Max.X != r.w-r.margin {
								t.Errorf("show5 moreBox Max.X = %d, want right margin %d", plan.moreBox.Max.X, r.w-r.margin)
							}
							if plan.moreBox.Min.Y < last.Max.Y+r.s(8) {
								t.Errorf("show5 moreBox %v is not stacked below last chip %v", plan.moreBox, last)
							}
						}
					}

					// Must never overlap bottom controls, artwork, modern title, or classic seek bar.
					back, play, next := r.musicButtons(tc.modern)
					obstacles := map[string]image.Rectangle{
						"done": r.doneButton(),
						"fav":  r.favButton(),
						"back": back,
						"play": play,
						"next": next,
					}
					if tc.modern {
						cover, details := r.modernMusicLayout()
						obstacles["cover"] = cover
						middle := r.h / 2
						shift := r.modernTextOffset(s, plan, s.radio.Title, s.radio.Artist, "")
						if panel.name != "show5" && shift != 0 {
							t.Errorf("modernTextOffset = %d on %s, want 0", shift, panel.name)
						}
						titleY := middle - r.s(69) + shift
						obstacles["modern-title"] = image.Rect(details.Min.X, titleY-capHeight(r.title), r.w, titleY+r.title.Metrics().Descent.Ceil())
						if tc.seekBar {
							obstacles["modern-seekbar"] = image.Rect(details.Min.X, middle+r.s(72)-r.s(seekReach), details.Max.X, middle+r.s(72)+r.s(seekReach))
						}
						artistBot := titleY + r.s(47) - r.s(8) + r.small.Metrics().Descent.Ceil()
						if tc.seekBar && artistBot > middle+r.s(72)-r.s(seekReach) {
							t.Errorf("modern artist bottom %d overlaps seek bar reach at %d", artistBot, middle+r.s(72)-r.s(seekReach))
						}
						if artistBot > play.Min.Y {
							t.Errorf("modern artist bottom %d overlaps play button at %d", artistBot, play.Min.Y)
						}
					} else {
						if tc.seek {
							sb, sf := r.seekButtons(false)
							obstacles["seek-back"] = sb
							obstacles["seek-fwd"] = sf
						}
						if tc.spoken {
							obstacles["speed"] = r.speedButton(speedWord(s.speed), s.libraryWord, false)
						}
						if tc.seekBar {
							mid := r.s(150) - r.s(9)
							obstacles["classic-seekbar"] = image.Rect(r.w/2, mid-r.s(seekReach), r.w-r.margin, mid+r.s(seekReach))
						}
					}
					for _, b := range boxes {
						for name, ob := range obstacles {
							if b.Overlaps(ob) {
								t.Errorf("timer box %v overlaps %s %v", b, name, ob)
							}
						}
					}
				})
			}
		}
	}

	// Verify expected per-device caps: Show 5 Classic stacks as many chips (up to maxTimerCards)
	// as fit between the corner date and the controls' top, matching Show 8 Classic; Show 5 Modern
	// shows one full-size chip right-aligned under the date with "+N more" stacked beneath it.
	r5 := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers[:2]...), false, false); len(p.chips) != 2 || !p.moreBox.Empty() {
		t.Errorf("Show 5 Classic with 2 timers: got %d chips, more=%v; want 2 chips and no more pill", len(p.chips), p.moreBox)
	}
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers[:3]...), false, false); len(p.chips) != 3 || !p.moreBox.Empty() {
		t.Errorf("Show 5 Classic with 3 timers: got %d chips, more=%v; want 3 chips and no more pill", len(p.chips), p.moreBox)
	}
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers...), false, false); len(p.chips) != 3 || p.moreBox.Empty() || !strings.Contains(p.moreText, "+2") {
		t.Errorf("Show 5 Classic with 5 timers: got %d chips, more=%q %v; want 3 chips and +2 more", len(p.chips), p.moreText, p.moreBox)
	}
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, true, fiveTimers[:1]...), true, false); len(p.chips) != 1 || !p.moreBox.Empty() || p.chips[0].box.Dy() < r5.s(40) {
		t.Errorf("Show 5 Modern with 1 timer: got %d chips, bounds=%v, more=%v; want 1 full-size chip and no more pill", len(p.chips), p.bounds, p.moreBox)
	}
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, true, fiveTimers[:2]...), true, false); len(p.chips) != 1 || p.moreBox.Empty() || p.moreBox.Min.Y < p.chips[0].box.Max.Y+r5.s(8) || p.moreBox.Max.X != r5.w-r5.margin {
		t.Errorf("Show 5 Modern with 2 timers: got %d chips, more=%v (bounds=%v); want 1 chip and stacked +1 more", len(p.chips), p.moreBox, p.bounds)
	}
	if p := r5.planNowPlayingTimers(nowPlayingTimerScene(at, true, fiveTimers[:3]...), true, false); len(p.chips) != 1 || p.moreBox.Empty() || p.moreBox.Min.Y < p.chips[0].box.Max.Y+r5.s(8) || p.moreBox.Max.X != r5.w-r5.margin {
		t.Errorf("Show 5 Modern with 3 timers: got %d chips, more=%v (bounds=%v); want 1 chip and stacked +2 more", len(p.chips), p.moreBox, p.bounds)
	}
	// Long 2-line title with seek bar and 3 timers on Show 5 Modern: shifts cleanly within bounds
	// without overlapping the seek bar.
	longModern := nowPlayingTimerScene(at, true, fiveTimers[:3]...)
	longModern.radio.Title = "A Very Long Track Title That Wraps Across the Screen"
	longModern.musicPosition = media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}
	longPlan := r5.planNowPlayingTimers(longModern, true, false)
	longShift := r5.modernTextOffset(longModern, longPlan, longModern.radio.Title, longModern.radio.Artist, "")
	if longShift <= 0 {
		t.Errorf("Show 5 Modern with long 2-line title and 3 timers: shift = %d, want > 0", longShift)
	}
	mid5 := r5.h / 2
	seekTop5 := mid5 + r5.s(72) - r5.s(seekReach)
	if artistBot := mid5 - r5.s(69) + longShift + 2*r5.s(47) - r5.s(8) + r5.small.Metrics().Descent.Ceil(); artistBot > seekTop5 {
		t.Errorf("Show 5 Modern 2-line title artist bottom %d overlaps seek bar reach %d", artistBot, seekTop5)
	}
	r5.draw(longModern)

	r8 := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	if p := r8.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers[:2]...), false, false); len(p.chips) != 2 || !p.moreBox.Empty() {
		t.Errorf("Show 8 Classic with 2 timers: got %d chips, more=%v; want 2 chips and no more pill", len(p.chips), p.moreBox)
	}
	if p := r8.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers[:3]...), false, false); len(p.chips) != 3 || !p.moreBox.Empty() {
		t.Errorf("Show 8 Classic with 3 timers: got %d chips, more=%v; want 3 chips and no more pill", len(p.chips), p.moreBox)
	}
	if p := r8.planNowPlayingTimers(nowPlayingTimerScene(at, false, fiveTimers...), false, false); len(p.chips) != 3 || p.moreBox.Empty() {
		t.Errorf("Show 8 Classic with 5 timers: got %d chips, more=%v; want 3 chips and +2 more", len(p.chips), p.moreBox)
	}
	if p := r8.planNowPlayingTimers(nowPlayingTimerScene(at, true, fiveTimers[:2]...), true, false); len(p.chips) != 2 || !p.moreBox.Empty() {
		t.Errorf("Show 8 Modern with 2 timers: got %d chips, more=%v; want 2 chips and no more pill", len(p.chips), p.moreBox)
	}
	if p := r8.planNowPlayingTimers(nowPlayingTimerScene(at, true, fiveTimers[:3]...), true, false); len(p.chips) != 1 || p.moreBox.Empty() || p.moreBox.Min.Y < p.chips[0].box.Max.Y+r8.s(8) {
		t.Errorf("Show 8 Modern with 3 timers: got %d chips, more=%v; want 1 chip and stacked +2 more", len(p.chips), p.moreBox)
	}
}

// Drawing a running timer only changes pixels inside the chip area (title, artwork, and controls
// do not move), the progress ring updates as the timer runs down, the chip disappears at zero, and
// both dark and light themes render cleanly.
func TestNowPlayingTimerChipsRenderAndProgress(t *testing.T) {
	oldWalnut, oldAmber, oldCream, oldDim, oldEmber := walnut, amber, cream, dim, ember
	t.Cleanup(func() {
		walnut, amber, cream, dim, ember = oldWalnut, oldAmber, oldCream, oldDim, oldEmber
	})

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	one := timer.Countdown{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true}
	three := []timer.Countdown{
		one,
		{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
		{Name: "Bread", Total: 45 * time.Minute, Left: 32 * time.Minute, Active: true},
	}

	for _, modern := range []bool{false, true} {
		plain := testRenderer()
		plain.draw(nowPlayingTimerScene(at, modern))

		withOne := testRenderer()
		s1 := nowPlayingTimerScene(at, modern, one)
		plan := withOne.planNowPlayingTimers(s1, modern, false)
		withOne.draw(s1)

		box, differs := diffBox(withOne, plain)
		if !differs {
			t.Fatalf("modern=%v: drawing one timer did not change the frame", modern)
		}
		allowed := plan.bounds.Inset(-2)
		if modern {
			// On Show 5 Modern, the source label/title/artist block in details shifts down to keep
			// clear of the full-size chip; cover, clock/date, weather, and controls do not move.
			_, details := withOne.modernMusicLayout()
			seekTop := withOne.h/2 + withOne.s(72) - withOne.s(seekReach)
			textBand := image.Rect(details.Min.X, details.Min.Y, details.Max.X, seekTop)
			allowed = plan.bounds.Union(textBand).Inset(-2)
		}
		if !box.In(allowed) {
			t.Errorf("modern=%v: timer changed pixels over %v, outside allowed bounds %v", modern, box, allowed)
		}

		withThree := testRenderer()
		withThree.draw(nowPlayingTimerScene(at, modern, three...))
		if _, differs := diffBox(withThree, withOne); !differs {
			t.Errorf("modern=%v: three timers rendered identically to one timer", modern)
		}

		// Progress ring changes when elapsed fraction changes, keeping the same name and time text.
		earlyScene := nowPlayingTimerScene(at, modern, timer.Countdown{Name: "Pasta", Total: 6 * time.Minute, Left: 5 * time.Minute, Active: true})
		lateScene := nowPlayingTimerScene(at, modern, timer.Countdown{Name: "Pasta", Total: 20 * time.Minute, Left: 5 * time.Minute, Active: true})
		early := testRenderer()
		earlyPlan := early.planNowPlayingTimers(earlyScene, modern, false)
		early.draw(earlyScene)
		late := testRenderer()
		late.draw(lateScene)
		c := earlyPlan.chips[0]
		ringBox := image.Rect(c.box.Min.X+c.padL-1, c.box.Min.Y, c.box.Min.X+c.padL+c.ringD+2, c.box.Max.Y)
		ringDiff, ringChanged := diffBox(late, early)
		if !ringChanged {
			t.Errorf("modern=%v: progress ring did not change between 17%% and 75%% elapsed", modern)
		} else if !ringDiff.In(ringBox) {
			t.Errorf("modern=%v: progress ring diff %v fell outside ring bounds %v", modern, ringDiff, ringBox)
		}

		// Light theme renders cleanly without panicking and still draws the chip.
		applyTheme(themes[themeIndex("Paper")])
		lightPlain := testRenderer()
		lightPlain.draw(nowPlayingTimerScene(at, modern))
		lightOne := testRenderer()
		lightOne.draw(s1)
		if _, differs := diffBox(lightOne, lightPlain); !differs {
			t.Errorf("modern=%v: Paper light theme did not draw the timer chip", modern)
		}
		walnut, amber, cream, dim, ember = oldWalnut, oldAmber, oldCream, oldDim, oldEmber
	}

	// On Show 8 Modern, adding a timer never moves the label or track title at all.
	s8Plain := nowPlayingTimerScene(at, true)
	s8One := nowPlayingTimerScene(at, true, one)
	r8Plain := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	r8Plain.draw(s8Plain)
	r8One := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	r8Plan := r8One.planNowPlayingTimers(s8One, true, false)
	r8One.draw(s8One)
	if box, differs := diffBox(r8One, r8Plain); !differs || !box.In(r8Plan.bounds.Inset(-2)) {
		t.Errorf("Show 8 Modern: diffBox=%v (differs=%v), want strictly inside %v", box, differs, r8Plan.bounds)
	}
}

// Tapping a running timer chip (or its "+N more" pill) on Now Playing opens Alarms & Timers, the
// exact handler tapping running timers on the clock face triggers. Once the timer reaches zero,
// the tap target clears.
func TestNowPlayingTimerTapOpensAlarmsSheet(t *testing.T) {
	config.Use(t.TempDir() + "/state.json")
	firstrun.Finish()

	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	timers := []timer.Countdown{
		{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
		{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
		{Name: "Bread", Total: 45 * time.Minute, Left: 32 * time.Minute, Active: true},
		{Name: "Laundry", Total: 60 * time.Minute, Left: 48 * time.Minute, Active: true},
	}

	for _, modern := range []bool{false, true} {
		s := nowPlayingTimerScene(at, modern, timers...)
		r := testRenderer()
		plan := r.planNowPlayingTimers(s, modern, false)
		r.draw(s)

		if len(plan.chips) == 0 || plan.moreBox.Empty() {
			t.Fatalf("modern=%v: expected chip and +N more pill, got %d chips, more=%v", modern, len(plan.chips), plan.moreBox)
		}

		targets := map[string]image.Rectangle{
			"chip": plan.chips[0].box,
			"more": plan.moreBox,
		}
		for name, box := range targets {
			d := &Display{r: r, poke: make(chan struct{}, 1), on: true}
			d.view.Phase = "idle"
			mid := image.Pt((box.Min.X+box.Max.X)/2, (box.Min.Y+box.Max.Y)/2)
			d.gesture(touch.Gesture{Kind: touch.Tap, X: mid.X, Y: mid.Y})
			d.mu.Lock()
			open, cat := d.sheet, d.cat
			d.mu.Unlock()
			if !open || cat != catAlarms {
				t.Errorf("modern=%v tap on %s at %v: sheet=%v cat=%v, want sheet=true cat=catAlarms",
					modern, name, mid, open, cat)
			}
		}

		// Once the timer hits zero, the chip leaves and the tap target is cleared.
		mid := image.Pt((plan.chips[0].box.Min.X+plan.chips[0].box.Max.X)/2, (plan.chips[0].box.Min.Y+plan.chips[0].box.Max.Y)/2)
		r.draw(nowPlayingTimerScene(at, modern, timer.Countdown{Name: "Pasta", Total: 30 * time.Minute, Left: 0, Active: true}))
		if r.timersTapped(mid) {
			t.Errorf("modern=%v: timersTapped still true at %v after timer reached zero", modern, mid)
		}
	}
}

// Pressing one stacked timer chip tints only that chip and leaves its neighbor plain; lifting the
// finger restores the plain frame.
func TestNowPlayingTimerChipPressFeedback(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	s := nowPlayingTimerScene(at, false,
		timer.Countdown{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
		timer.Countdown{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
	)
	for _, panel := range []image.Point{{X: showWide, Y: showHigh}, {X: show8Wide, Y: show8High}} {
		screen := image.Rect(0, 0, panel.X, panel.Y)
		plain := newRenderer(image.NewRGBA(screen))
		plan := plain.planNowPlayingTimers(s, false, false)
		if len(plan.chips) != 2 {
			t.Fatalf("%dx%d: expected 2 chips, got %d", panel.X, panel.Y, len(plan.chips))
		}
		plain.draw(s)

		for i, c := range plan.chips {
			pressed := newRenderer(image.NewRGBA(screen))
			ps := s
			ps.press = pressView{on: true, at: image.Pt((c.box.Min.X+c.box.Max.X)/2, (c.box.Min.Y+c.box.Max.Y)/2)}
			pressed.draw(ps)

			box, differs := diffBox(pressed, plain)
			if !differs {
				t.Errorf("%dx%d chip %d: pressing at %v did not change pixels", panel.X, panel.Y, i, ps.press.at)
			} else if !box.In(c.box.Inset(-2)) {
				t.Errorf("%dx%d chip %d: press changed pixels over %v, outside chip %v", panel.X, panel.Y, i, box, c.box)
			}
			pressed.draw(s)
			if box, differs := diffBox(pressed, plain); differs {
				t.Errorf("%dx%d chip %d: frame still differs over %v after press cleared", panel.X, panel.Y, i, box)
			}
		}
	}
}

// Classic Now Playing clips long titles, artists, and lyrics against active timer chips so text
// stays strictly left of the chips instead of running underneath them.
func TestClassicNowPlayingClipsTextForTimerChips(t *testing.T) {
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	timers := []timer.Countdown{
		{Name: "Pasta", Total: 30 * time.Minute, Left: 7*time.Minute + 42*time.Second, Active: true},
		{Name: "Oven", Total: 30 * time.Minute, Left: 24*time.Minute + 10*time.Second, Active: true},
	}
	longTitle := "A Very Long Track Title That Would Otherwise Run Straight Under the Timer Chips"
	longArtist := "An Equally Long Artist Name That Would Otherwise Run Straight Under the Timer Chips"
	longLyric := home.Lyric{
		Line: "A very long lyric line currently being sung that would run straight under the timer chips",
		Next: "Another very long upcoming lyric line that would also run straight under the timer chips",
	}

	cases := []struct {
		name     string
		seekBar  bool
		hasLyric bool
	}{
		{"song", false, false},
		{"song-seekbar", true, false},
		{"lyrics-seekbar", true, true},
	}

	for _, panel := range []image.Point{{X: showWide, Y: showHigh}, {X: show8Wide, Y: show8High}} {
		screen := image.Rect(0, 0, panel.X, panel.Y)
		for _, tc := range cases {
			t.Run(fmt.Sprintf("%dx%d/%s", panel.X, panel.Y, tc.name), func(t *testing.T) {
				shortScene := nowPlayingTimerScene(at, false, timers...)
				shortScene.radio.Title = "A"
				shortScene.radio.Artist = "B"
				longScene := nowPlayingTimerScene(at, false, timers...)
				longScene.radio.Title = longTitle
				longScene.radio.Artist = longArtist
				if tc.seekBar {
					pos := media.Position{At: at, Pos: 86 * time.Second, Dur: 222 * time.Second, Rate: 1}
					shortScene.musicPosition = pos
					longScene.musicPosition = pos
				}
				if tc.hasLyric {
					shortScene.hasLyric = true
					shortScene.lyric = home.Lyric{Line: "A", Next: "B"}
					longScene.hasLyric = true
					longScene.lyric = longLyric
				}

				shortR := newRenderer(image.NewRGBA(screen))
				shortR.draw(shortScene)
				longR := newRenderer(image.NewRGBA(screen))
				plan := longR.planNowPlayingTimers(longScene, false, tc.seekBar)
				if len(plan.chips) != 2 {
					t.Fatalf("expected 2 chips, got %d", len(plan.chips))
				}
				if tc.seekBar {
					bandY := longR.s(225)
					if tc.hasLyric {
						bandY = longR.s(200)
					}
					if plan.clearX(bandY-longR.s(40), bandY+longR.s(20)) == 0 {
						t.Fatalf("expected timer chips %v to overlap Classic text band around y=%d", plan.bounds, bandY)
					}
				}
				longR.draw(longScene)

				if _, differs := diffBox(longR, shortR); !differs {
					t.Fatal("long text rendered identically to short text")
				}

				// Draw only the text layer onto a blank canvas as well, so even opaque chip fills
				// cannot hide glyphs that wandered under a chip rectangle.
				textOnly := newRenderer(image.NewRGBA(screen))
				if tc.hasLyric {
					textOnly.lyricLines(longScene.lyric, longScene.radio, plan)
				} else {
					textOnly.songLines(longScene.radio.Title, longScene.radio.Artist, plan)
				}
				drew := false
				for i := 3; i < len(textOnly.dst.Pix); i += 4 {
					if textOnly.dst.Pix[i] != 0 {
						drew = true
						break
					}
				}
				if !drew {
					t.Fatal("text layer drew no pixels")
				}

				for i, c := range plan.chips {
					guard := image.Rect(c.box.Min.X-plan.gap/2, c.box.Min.Y, panel.X, c.box.Max.Y)
					for y := guard.Min.Y; y < guard.Max.Y; y++ {
						for x := guard.Min.X; x < guard.Max.X; x++ {
							if longR.dst.RGBAAt(x, y) != shortR.dst.RGBAAt(x, y) {
								t.Fatalf("chip %d (%v): full render differs at (%d,%d) inside guard %v", i, c.box, x, y, guard)
							}
							if textOnly.dst.RGBAAt(x, y).A != 0 {
								t.Fatalf("chip %d (%v): text pixel drawn at (%d,%d) inside guard %v", i, c.box, x, y, guard)
							}
						}
					}
				}
			})
		}
	}
}
