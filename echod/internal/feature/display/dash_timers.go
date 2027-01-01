//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"log/slog"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// The running timers over the dashboard (#1152). With a dashboard as the home page a timer was not seen
// until it rang: now the next one's name and time left are in a small chip at the bottom right, with a
// "+N more" beside it, and a tap on either opens Alarms & Timers. The bottom, because Home Assistant's
// own tabs and buttons are along a page's top. It is Now Playing's chip, drawn by drawNowPlayingTimers.
//
// The Spot has no chip: its rim already shows the soonest timer's time left round the dashboard.

// dashTimersFrom is how far across the screen, in percent, the chip may start: right of the arrows in
// the middle of a Tessera page's foot. A long name is cut to fit.
const dashTimersFrom = 62

// planDashTimers lays out the chip over the dashboard with its foot clear of foot, the panel's own foot
// or the top of what the page says there. None while something else has that corner: the volume, an
// announcement's strip, the list of apps.
func (r *renderer) planDashTimers(s scene, foot int) nowPlayingTimersPlan {
	run := nowPlayingTimers(s)
	if len(run) == 0 || s.showVolume || s.announceRecording || s.showAnnouncement || s.appsPop {
		return nowPlayingTimersPlan{}
	}
	nameFace, timeFace := r.faces().sub, r.styleFace(true, 24)
	high := max(r.s(40), capHeight(timeFace)+r.s(16))
	c := nowPlayingTimerChip{
		timer: run[0], left: timer.LeftText(run[0].Left), nameFace: nameFace, timeFace: timeFace,
		ringD: r.s(21), strokeW: max(float64(r.s(3)), 2.5), padL: r.s(12), ringGap: r.s(9), wordGap: r.s(10),
	}
	plan := nowPlayingTimersPlan{gap: r.s(14), night: s.nightDim}
	right, bottom := r.w-r.margin, foot-r.s(12)
	left := r.w * dashTimersFrom / 100

	if more := len(run) - 1; more > 0 {
		plan.moreFace = r.micro
		plan.moreText = strings.TrimSpace(fmt.Sprintf(tr("d_more"), more))
		w, h := r.width(plan.moreFace, plan.moreText)+2*r.s(12), max(r.s(28), capHeight(plan.moreFace)+r.s(12))
		y := bottom - high + (high-h)/2
		plan.moreBox = image.Rect(right-w, y, right, y+h)
		plan.bounds = plan.moreBox
		right -= w + r.s(8)
	}

	wide := c.padL + c.ringD + c.ringGap + r.width(timeFace, c.left) + r.s(15)
	if room := right - left - wide - c.wordGap; room > 0 {
		if name := r.clipTo(nameFace, timerName(c.timer), room); r.width(nameFace, name) <= room {
			c.name = name
			wide += r.width(nameFace, name) + c.wordGap
		}
	}
	c.box = image.Rect(right-wide, bottom-high, right, bottom)
	plan.chips = []nowPlayingTimerChip{c}
	plan.bounds = plan.bounds.Union(c.box)
	return plan
}

// pressOnTimers is whether the finger is on the chip, so the tile under it does not show the press.
func (r *renderer) pressOnTimers(plan nowPlayingTimersPlan) bool {
	return r.press.on && len(plan.chips) > 0 && r.press.at.In(plan.bounds.Inset(-r.s(8)))
}

// openDashTimers is a tap on the chip: Alarms & Timers, which lists every timer.
func (d *Display) openDashTimers() {
	if d.OpenSheet("alarms") {
		slog.Info("screen: timers by touch, over the dashboard")
	}
}
