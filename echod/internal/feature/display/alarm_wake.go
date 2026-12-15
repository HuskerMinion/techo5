//go:build !dot && !spot

package display

import (
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/phone"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
)

// The alarm sheet wakes the screen. While an alarm panel the Tessera page follows is pending (somebody
// came in and the entry delay counts) or triggered, and the screen can take the code that disarms it (or
// none is needed), the screen lights, and the alarm sheet comes up on its keypad with Disarm chosen, red
// over the whole glass, as Tessera's own screens do (docs/ALARM_PANEL.md, "When the alarm goes off").
// During the exit delay (arming) nothing opens by itself. The drawn dashboard follows only the entities
// of the page it shows, while it is shown, so it does not wake the screen.

// alarmEpisodes are the panels whose pending or triggered episode has been handled, by entity: opened,
// or closed by hand, or left quiet. It is forgotten when the panel leaves both states, so a new episode
// opens the sheet again and the same one does not, once it was closed.
var alarmEpisodes = struct {
	mu   sync.Mutex
	seen map[string]bool
}{seen: map[string]bool{}}

// alarmDeferred is set when a check skipped an episode because a call or an add-on's page held the
// screen: the frame loop then looks again (alarmFrameCheck), and otherwise costs one atomic load.
var alarmDeferred atomic.Bool

// alarmFrameCheck is the frame loop's look: only while a check has been deferred.
func (d *Display) alarmFrameCheck() {
	if alarmDeferred.Load() {
		d.alarmWakeCheck()
	}
}

// alarmActive is whether a state is one the screen wakes for.
func alarmActive(state string) bool { return state == "pending" || state == "triggered" }

// alarmCallUp is whether a phone or intercom call is on the screen; a variable for the tests.
var alarmCallUp = func() bool { return phone.Get().State().Phase != phone.Idle }

// alarmWakeCheck looks at every alarm panel of the Tessera layout, those with no cell too, and opens the
// sheet for one that has gone pending or triggered since it last was not.
func (d *Display) alarmWakeCheck() {
	if dashboard.Get().ActiveMode() != config.DashboardTessera {
		return
	}
	alarmDeferred.Store(false) // set again below if something holds the screen
	for _, entity := range tessera.Entities("alarm_control_panel") {
		now, ok := (tessSheets{}).AlarmNow(entity)
		if !ok {
			continue
		}
		alarmEpisodes.mu.Lock()
		if !alarmActive(now.State) {
			delete(alarmEpisodes.seen, entity)
			alarmEpisodes.mu.Unlock()
			// The alarm is over: a sheet that came up for it goes, with what was typed, whether or not
			// a frame is drawing it (a call, an add-on's page or a turn may be over it).
			d.mu.Lock()
			s := d.dashAlarm
			d.mu.Unlock()
			if s != nil && s.auto && s.entity == entity {
				d.alarmClose(s)
			}
			continue
		}
		done := alarmEpisodes.seen[entity]
		if !done && now.WakeOff {
			alarmEpisodes.seen[entity] = true // this screen stays quiet for the episode
			done = true
		}
		alarmEpisodes.mu.Unlock()
		if done {
			continue
		}
		// What a call or an add-on's reserved screen holds waits: the episode is still open, so the sheet
		// comes up as soon as they let go.
		if alarmCallUp() || addonHoldingNow() {
			alarmDeferred.Store(true)
			continue
		}
		v := (&alarmSheet{entity: entity}).view(now, alarmClock())
		if len(v.buttons) == 0 || (v.buttons[0].coded && !v.keypad) {
			continue // a code the screen cannot type: it does not wake for what it cannot answer
		}
		// Claimed only now, looking again in the same hold: of two checks at once (Tessera, the phone, the
		// frame loop) only one opens it, and one that could not answer never kept the other from it.
		alarmEpisodes.mu.Lock()
		claimed := alarmEpisodes.seen[entity]
		alarmEpisodes.seen[entity] = true
		alarmEpisodes.mu.Unlock()
		if claimed {
			continue
		}
		d.openAlarmAuto(entity)
	}
}

// openAlarmAuto lights the screen and puts the alarm sheet up over everything but a call, the Settings
// Lock's pad giving way to it.
func (d *Display) openAlarmAuto(entity string) {
	slog.Info("dashboard alarm wake", "entity", entity)
	closePIN() // the alarm wins over the Settings Lock's pad
	d.mu.Lock()
	on := d.on
	d.nightDark = false
	d.mu.Unlock()
	if !on && !coverClosed() {
		d.apply(true, d.ceilingOrDefault(), false) // not under a closed cover: it waits there until it opens
	}
	s := &alarmSheet{entity: entity, auto: true}
	s.touch(d)
	d.mu.Lock()
	old := d.dashAlarm
	d.dashAlarm = s
	// The dashboard page, held over the night as a tap on the night light holds it, with whatever else was
	// up put away.
	d.dash, d.dashHeld, d.dashTouched, d.dashNight = true, true, time.Now(), true
	d.drawer, d.sheet, d.deckUp = false, false, false
	d.customs.up = ""
	// The dashboard's other sheets go too: drawn after it and asked about a tap first, one left up would
	// cover the keypad and take its taps.
	d.dashColor, d.dashMedia, d.dashClimate, d.dashFan, d.dashLibrary, d.dashVacuum = nil, nil, nil, nil, nil, nil
	d.mu.Unlock()
	old.clear()
	d.wake()
}

// alarmUrgent is whether the sheet that is up opened by itself and its panel is still pending or
// triggered: the screen is kept lit for it, and it comes before the page that was up.
func (d *Display) alarmUrgent() bool {
	d.mu.Lock()
	s := d.dashAlarm
	d.mu.Unlock()
	return alarmSheetUrgent(s)
}

// alarmSheetUrgent is alarmUrgent for a sheet already in hand.
func alarmSheetUrgent(s *alarmSheet) bool {
	if s == nil || !s.auto {
		return false
	}
	now, ok := alarmNow(s.entity)
	return ok && alarmActive(now.State)
}

// alarmOverCast is whether an alarm going off puts its keypad over a cast: the cast goes on playing
// behind the sheet, and comes back when the alarm is over or answered.
func (d *Display) alarmOverCast() bool {
	return dashboard.Get().ActiveMode() == config.DashboardTessera && d.alarmUrgent()
}

// alarmSleep is the screen going to sleep: the code goes, and the sheet with it, except one that opened
// by itself for an alarm that is still going, which stays for the screen to light again.
func (d *Display) alarmSleep() {
	d.mu.Lock()
	s := d.dashAlarm
	d.mu.Unlock()
	if s == nil {
		return
	}
	if s.auto && d.alarmUrgent() {
		s.mu.Lock()
		s.code, s.action = "", ""
		s.mu.Unlock()
		return
	}
	d.alarmClose(s) // the one that was looked at, not one that came up since
}
