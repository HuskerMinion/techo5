//go:build !dot && !spot

package display

import (
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// A timer running while a streamed dashboard is the page is drawn over the foot of the picture, at the
// left and nowhere else, and is a tap that opens Alarms & Timers; with none running, or only paused
// ones, the page is the picture alone and has no such tap.
func TestRunningTimersShowOverTheStreamedDashboard(t *testing.T) {
	streamedPicture(t)
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	run := []timer.Countdown{
		{ID: "a", Name: "Pasta", Total: 10 * time.Minute, Left: 272 * time.Second, Active: true},
		{ID: "b", Name: "Rice", Total: 20 * time.Minute, Left: 12 * time.Minute, Active: true},
	}
	for _, panel := range showPanels() {
		frame := func(timers ...timer.Countdown) (*image.RGBA, *renderer) {
			img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
			r := newRenderer(img)
			r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardStreamed,
				dash: dashboard.View{Ready: true}, timers: timers})
			return img, r
		}
		plain, _ := frame()
		paused, rp := frame(timer.Countdown{Name: "Pasta", Total: time.Minute, Left: 30 * time.Second})
		shown, r := frame(run...)

		if n := changedIn(plain, paused, plain.Rect); n != 0 || !rp.timersAt.Empty() {
			t.Errorf("%s: a paused timer changed %d pixels or made a tap (%v)", panel.name, n, rp.timersAt)
		}
		zone := r.timersAt
		if zone.Empty() || changedIn(plain, shown, zone) == 0 || inkIn(shown, zone, amber) == 0 {
			t.Fatalf("%s: running timers drew nothing over the page (tap %v)", panel.name, zone)
		}
		if zone.Min.X < 0 || zone.Max.X > panel.wide*dashTimersWide/100+r.s(8) || zone.Max.Y > panel.high {
			t.Errorf("%s: the timers' tap %v is out of the room for them", panel.name, zone)
		}
		if zone.Min.Y < panel.high-r.s(80) {
			t.Errorf("%s: the timers' tap %v reaches above the foot", panel.name, zone)
		}
		mid := image.Pt((zone.Min.X+zone.Max.X)/2, (zone.Min.Y+zone.Max.Y)/2)
		if !r.timersTapped(mid) {
			t.Errorf("%s: a tap at the middle of the timers %v did not land on them", panel.name, zone)
		}
		// Only the chips: the page above the foot and the corner where "not live" goes are the picture's.
		above := image.Rect(0, 0, panel.wide, zone.Min.Y-r.s(8))
		corner := image.Rect(panel.wide*dashTimersWide/100, 0, panel.wide, panel.high)
		if n := changedIn(plain, shown, above) + changedIn(plain, shown, corner); n != 0 {
			t.Errorf("%s: the timers changed %d pixels outside their place", panel.name, n)
		}
	}
}

// Many timers and long names keep to the room: the soonest is always there, the rest are "+n", and the
// chips stay clear of the corner at the right and of the line along the foot that says what went wrong.
func TestDashTimersKeepToTheirRoom(t *testing.T) {
	at := time.Date(2026, 12, 22, 12, 0, 0, 0, time.Local)
	names := []string{"Roast chicken in the big oven on the bottom rack", "Oven", "Pasta", "Rice", "Eggs"}
	var many []timer.Countdown
	for i, name := range names {
		many = append(many, timer.Countdown{ID: name, Name: name, Total: time.Hour,
			Left: time.Duration(i+1) * 7 * time.Minute, Active: true})
	}
	for _, panel := range showPanels() {
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		r := newRenderer(img)
		for _, foot := range []int{panel.high, panel.high - r.s(36)} {
			plan := r.planDashTimers(scene{now: at, timers: many}, foot)
			if len(plan.chips) == 0 || len(plan.chips) > maxTimerCards {
				t.Fatalf("%s: %d chips for 5 timers", panel.name, len(plan.chips))
			}
			if plan.chips[0].timer.ID != names[0] {
				t.Errorf("%s: the first chip is %q, not the soonest", panel.name, plan.chips[0].timer.ID)
			}
			if plan.moreBox.Empty() {
				t.Errorf("%s: no \"+n\" for the timers left out", panel.name)
			}
			if plan.bounds.Max.X > panel.wide*dashTimersWide/100 || plan.bounds.Max.Y > foot || plan.bounds.Min.X < 0 {
				t.Errorf("%s: chips at %v are out of their room at foot %d", panel.name, plan.bounds, foot)
			}
			for i, c := range plan.chips {
				if i > 0 && c.box.Min.X < plan.chips[i-1].box.Max.X {
					t.Errorf("%s: chip %d overlaps the one before", panel.name, i)
				}
			}
		}
	}
}
