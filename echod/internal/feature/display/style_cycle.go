//go:build !dot

package display

import (
	"log/slog"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
)

// Configurable swipe rotation and optional auto-cycle for home faces (built-in clock styles and
// installed add-on home faces). Empty/default config keeps today's exact behavior: all installed
// faces in default order, no auto-cycle.

// swipeFaceKey turns a ClockStyle value into the non-empty key stored in SwipeOrder / SwipeExclude
// and submitted by the setup page.
func swipeFaceKey(value string) string {
	if value == styleClassic {
		return config.ClassicSwipeKey
	}
	return value
}

// swipeFaceOptions lists every home face installed now (built-in styles then installed add-on home
// faces) in default order, for the setup page's swipe checklist.
func swipeFaceOptions() []setup.SwipeFace {
	list := clockStyleList()
	out := make([]setup.SwipeFace, len(list))
	for i, c := range list {
		out[i] = setup.SwipeFace{Key: swipeFaceKey(c.value), Label: c.label}
	}
	return out
}

// swipeClockStyles returns the installed home faces that take part in swipe and auto-cycle, in the
// owner's order. Empty order and exclude return installed unchanged. Listed faces that are no longer
// installed are skipped, and faces installed after the list was saved are appended automatically.
func swipeClockStyles(installed []clockStyleChoice, order, exclude []string) []clockStyleChoice {
	if len(order) == 0 && len(exclude) == 0 {
		return installed
	}
	byKey := make(map[string]clockStyleChoice, len(installed))
	for _, c := range installed {
		byKey[swipeFaceKey(c.value)] = c
	}
	off := make(map[string]bool, len(exclude))
	for _, k := range exclude {
		off[k] = true
	}
	seen := make(map[string]bool, len(installed))
	out := make([]clockStyleChoice, 0, len(installed))
	for _, k := range order {
		if seen[k] {
			continue
		}
		c, ok := byKey[k]
		if !ok {
			continue
		}
		seen[k] = true
		if !off[k] {
			out = append(out, c)
		}
	}
	for _, c := range installed {
		k := swipeFaceKey(c.value)
		if seen[k] {
			continue
		}
		seen[k] = true
		if !off[k] {
			out = append(out, c)
		}
	}
	return out
}

// swipeFacesNow is the faces the swipe and the auto-cycle take now: the owner's list without the
// music page while nothing plays, waits or rests paused, which then has nothing to say. The face
// stood on is kept whatever plays, so a step from a music page gone quiet goes to the next face
// rather than to the first.
func swipeFacesNow(current string) []clockStyleChoice {
	sc := config.Get().Screen
	return swipeFaces(sc.SwipeOrder, sc.SwipeExclude, current, musicFaceWanted(home.Get().Radio()))
}

// swipeFaces is swipeClockStyles without the music page when it has nothing to say and is not the
// face stood on.
func swipeFaces(order, exclude []string, current string, musicWanted bool) []clockStyleChoice {
	list := swipeClockStyles(clockStyleList(), order, exclude)
	if musicWanted || current == styleMusic {
		return list
	}
	out := make([]clockStyleChoice, 0, len(list))
	for _, c := range list {
		if c.value != styleMusic {
			out = append(out, c)
		}
	}
	return out
}

// stepSwipeStyle picks the next (+1) or previous (-1) face in list from current. When current is not
// in list, it steps to the first listed face so a face picked directly stays up until swiped or
// cycled. A single-face list re-picks that face so a swipe still shows its name; callers that skip
// no-op transitions check whether the chosen face changed.
func stepSwipeStyle(list []clockStyleChoice, current string, step int) (clockStyleChoice, bool) {
	if len(list) == 0 {
		return clockStyleChoice{}, false
	}
	idx := -1
	for i, c := range list {
		if c.value == current {
			idx = i
			break
		}
	}
	if idx < 0 {
		return list[0], true
	}
	n := len(list)
	next := ((idx+step)%n + n) % n
	return list[next], true
}

// cycleFace keeps the face auto-cycle has displayed last, or the one a swipe turned to while
// auto-cycle is on, in memory so stepping through faces does not write and fsync state.json on
// eMMC flash on every step. Any explicit face pick (setup page, on-screen settings, Home
// Assistant) or turning auto-cycle off clears it.
var cycleFace struct {
	mu     sync.Mutex
	active bool
	value  string
}

func setCycleStyle(v string) {
	cycleFace.mu.Lock()
	cycleFace.active, cycleFace.value = true, v
	cycleFace.mu.Unlock()
}

func clearCycleStyle() {
	cycleFace.mu.Lock()
	cycleFace.active, cycleFace.value = false, ""
	cycleFace.mu.Unlock()
}

// activeCycleStyle returns the transient cycled face when auto-cycle is enabled and the face is
// still installed; otherwise ("", false). A swipe while auto-cycle is on stores its face here too,
// so neither writes flash until the owner picks one for real.
func activeCycleStyle(list []clockStyleChoice) (string, bool) {
	if !config.Get().Screen.StyleCycleActive() {
		return "", false
	}
	cycleFace.mu.Lock()
	active, v := cycleFace.active, cycleFace.value
	cycleFace.mu.Unlock()
	if !active {
		return "", false
	}
	for _, c := range list {
		if c.value == v {
			return v, true
		}
	}
	clearCycleStyle()
	return "", false
}

// styleCycleTolerance lets a redraw that wakes slightly before the full dwell (e.g. 59.99 s on a
// 60-second dwell) still step on that interval instead of waiting another full redraw period,
// while staying under half a second so 1-second redraws do not fire a second early.
const styleCycleTolerance = 500 * time.Millisecond

// styleCycle tracks eligible display time toward the next auto-cycle step. Time freezes while
// ineligible (turns, sheets, rings, Now Playing, overlays, screen off or dimmed to the night light)
// and resumes when the plain clock is back.
type styleCycle struct {
	mu           sync.Mutex
	lastTick     time.Time
	elapsed      time.Duration
	lastInterval int
}

// tick advances the auto-cycle timer to now and returns true when intervalSec seconds of eligible
// time have accumulated (within styleCycleTolerance).
func (c *styleCycle) tick(now time.Time, eligible bool, intervalSec int) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if intervalSec <= 0 || !config.ValidStyleCycleSeconds(intervalSec) {
		c.lastTick, c.elapsed, c.lastInterval = time.Time{}, 0, 0
		return false
	}
	if intervalSec != c.lastInterval {
		c.lastInterval = intervalSec
		c.elapsed = 0
		if eligible {
			c.lastTick = now
		} else {
			c.lastTick = time.Time{}
		}
		return false
	}
	if !eligible {
		c.lastTick = time.Time{}
		return false
	}
	if c.lastTick.IsZero() {
		c.lastTick = now
		return false
	}
	if dt := now.Sub(c.lastTick); dt > 0 {
		c.elapsed += dt
	}
	c.lastTick = now
	interval := time.Duration(intervalSec) * time.Second
	if c.elapsed >= interval-styleCycleTolerance {
		// Carry any overshoot into the next interval so late redraws do not drift the cadence.
		c.elapsed = max(c.elapsed-interval, 0)
		if c.elapsed >= interval-styleCycleTolerance {
			// A stall of about two intervals or more would leave a carry that steps again on the very
			// next frame and skip a face: start the next interval afresh instead.
			c.elapsed = 0
		}
		return true
	}
	return false
}

// nextWait reports how long remains until the next auto-cycle step, or (0, false) when cycling is
// off, invalid, or currently paused.
func (c *styleCycle) nextWait(intervalSec int) (time.Duration, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if intervalSec <= 0 || !config.ValidStyleCycleSeconds(intervalSec) || c.lastTick.IsZero() {
		return 0, false
	}
	left := time.Duration(intervalSec)*time.Second - c.elapsed
	if left <= 0 {
		return 0, true
	}
	return left, true
}

// pause freezes elapsed auto-cycle time without resetting it while the screen is off or covered.
func (c *styleCycle) pause() {
	c.mu.Lock()
	c.lastTick = time.Time{}
	c.mu.Unlock()
}

// reset restarts the auto-cycle countdown from zero.
func (c *styleCycle) reset() {
	c.mu.Lock()
	c.lastTick, c.elapsed = time.Time{}, 0
	c.mu.Unlock()
}

// styleCycleStep advances auto-cycle when eligible and returns true if the displayed face changed.
// It never wakes the screen or writes flash.
func (d *Display) styleCycleStep(now time.Time, eligible bool) bool {
	sc := config.Get().Screen
	if !sc.StyleCycleActive() {
		d.styleCycle.reset()
		clearCycleStyle()
		return false
	}
	if !d.styleCycle.tick(now, eligible, sc.StyleCycleSeconds) {
		return false
	}
	cur := clockStyle()
	list := swipeFacesNow(cur)
	next, ok := stepSwipeStyle(list, cur, +1)
	if !ok || next.value == cur {
		return false
	}
	setCycleStyle(next.value)
	slog.Info("screen: clock style by auto-cycle", "style", next.label)
	return true
}

// styleCycleWait returns the time remaining until the next auto-cycle step while cycling is
// enabled and eligible, so frame() does not sleep past the step on slow-redrawing faces.
func (d *Display) styleCycleWait(eligible bool) (time.Duration, bool) {
	if !eligible || !config.Get().Screen.StyleCycleActive() {
		return 0, false
	}
	return d.styleCycle.nextWait(config.Get().Screen.StyleCycleSeconds)
}

// setStyleCycleFromSettings turns auto-cycle on and off from the swipe-down Settings, from what its
// switch shows. On resumes at the dwell set on the setup page, or starts at the suggested one where none
// is set; off leaves the same faces to swipes alone (#1156).
func (d *Display) setStyleCycleFromSettings() {
	sc := config.Get().Screen
	on, dwell := !sc.StyleCycleActive(), 0
	if on && (sc.StyleCycleSeconds == 0 || !config.ValidStyleCycleSeconds(sc.StyleCycleSeconds)) {
		dwell = config.DefaultStyleCycleSeconds
	}
	if err := config.Set().Screen().StyleCycle(on, dwell); err != nil {
		slog.Error("saving the auto-cycle setting failed", "err", err)
		return
	}
	slog.Info("screen: auto-cycle by the settings sheet", "on", on, "seconds", config.Get().Screen.StyleCycleSeconds)
	d.swipeRotationChanged()
}

// swipeRotationChanged resets auto-cycle state after the owner saves swipe face settings on the
// setup page, returning the displayed face to the saved ClockStyle if auto-cycle was turned off.
func (d *Display) swipeRotationChanged() {
	clearCycleStyle()
	d.styleCycle.reset()
	d.wake()
}
