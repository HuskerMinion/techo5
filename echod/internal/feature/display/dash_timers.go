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
// until it rang: now the first timers' names and times left are in small chips at the bottom right, as
// many as the corner has room for (three at most), with a "+N more" beside them for the rest, and a tap
// on any opens Alarms & Timers. The bottom, because Home Assistant's own tabs and buttons are along a
// page's top. They are Now Playing's chips, drawn by drawNowPlayingTimers.
//
// The Spot has no chip: its rim already shows the soonest timer's time left round the dashboard.

// dashTimersFrom is how far across the screen, in percent, the chip may start: right of the arrows in
// the middle of a Tessera page's foot. A long name is cut to fit.
const dashTimersFrom = 62

// planDashTimers lays out the chips over the dashboard with their foot clear of foot, the panel's own foot
// or the top of what the page says there. None while something else has that corner: the volume, an
// announcement's strip, the list of apps.
func (r *renderer) planDashTimers(s scene, foot int) nowPlayingTimersPlan {
	run := nowPlayingTimers(s)
	if len(run) == 0 || s.showVolume || s.announceRecording || s.showAnnouncement || s.appsPop {
		return nowPlayingTimersPlan{}
	}
	nameFace, timeFace := r.faces().sub, r.styleFace(true, 24)
	high := max(r.s(40), capHeight(timeFace)+r.s(16))
	right, bottom := r.w-r.margin, foot-r.s(12)
	left := r.w * dashTimersFrom / 100
	gap, wordGap := r.s(8), r.s(10)

	// chip is a timer's chip without its name, which is added to the room the others leave.
	chip := func(t timer.Countdown) nowPlayingTimerChip {
		c := nowPlayingTimerChip{
			timer: t, left: timer.LeftText(t.Left), nameFace: nameFace, timeFace: timeFace,
			ringD: r.s(21), strokeW: max(float64(r.s(3)), 2.5), padL: r.s(12), ringGap: r.s(9), wordGap: wordGap,
		}
		c.box = image.Rect(0, bottom-high, c.padL+c.ringD+c.ringGap+r.width(timeFace, c.left)+r.s(15), bottom)
		return c
	}

	// As many of the first timers as the corner has room for, soonest at the left, and "+N more" for the
	// rest. The soonest alone is always drawn, however little room there is.
	var plan nowPlayingTimersPlan
	for k := min(len(run), maxTimerCards); k >= 1; k-- {
		plan = nowPlayingTimersPlan{gap: r.s(14), night: s.nightDim}
		end := right
		if more := len(run) - k; more > 0 {
			plan.moreFace = r.micro
			plan.moreText = strings.TrimSpace(fmt.Sprintf(tr("d_more"), more))
			w, h := r.width(plan.moreFace, plan.moreText)+2*r.s(12), max(r.s(28), capHeight(plan.moreFace)+r.s(12))
			y := bottom - high + (high-h)/2
			plan.moreBox = image.Rect(right-w, y, right, y+h)
			plan.bounds = plan.moreBox
			end = plan.moreBox.Min.X - gap
		}
		chips := make([]nowPlayingTimerChip, k)
		room := end - left - (k-1)*gap
		for i := range chips {
			chips[i] = chip(run[i])
			room -= chips[i].box.Dx()
		}
		if room < 0 && k > 1 {
			continue
		}
		share := room/k - wordGap
		total := (k - 1) * gap
		for i := range chips {
			c := &chips[i]
			if share > 0 {
				if name := r.clipTo(nameFace, timerName(c.timer), share); r.width(nameFace, name) <= share {
					c.name = name
					c.box.Max.X += r.width(nameFace, name) + wordGap
				}
			}
			total += c.box.Dx()
		}
		x := end - total
		for _, c := range chips {
			c.box = image.Rect(x, c.box.Min.Y, x+c.box.Dx(), c.box.Max.Y)
			plan.chips = append(plan.chips, c)
			plan.bounds = plan.bounds.Union(c.box)
			x = c.box.Max.X + gap
		}
		break
	}
	return plan
}
// pressOnTimers is whether the finger is on the chip, so the tile under it does not show the press.
func (r *renderer) pressOnTimers(plan nowPlayingTimersPlan) bool {
	return r.press.on && len(plan.chips) > 0 && r.press.at.In(plan.bounds.Inset(-r.s(8)))
}

// openDashTimers is a tap on a chip: Alarms & Timers, which lists every timer.
func (d *Display) openDashTimers() {
	if d.OpenSheet("alarms") {
		slog.Info("screen: timers by touch, over the dashboard")
	}
}
