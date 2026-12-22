//go:build !dot && !spot

package display

import (
	"fmt"
	"image"

	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// The streamed dashboard is a picture of somebody else's page, so a timer running on the device was
// nowhere on it: with a dashboard as the idle page the clock, and with it the timers, is never up.
// Running timers are drawn over the foot of the picture as the Now Playing page draws them, small
// chips with the name and the time left, and a tap on them opens Alarms & Timers, which stops any.

// dashTimersWide is the share of the screen's width, in percent, the chips may take from the left: the
// "not live" chip is in the corner at the right.
const dashTimersWide = 60

// dashTimerNameMax is the widest a chip lets a timer's name be, so one long name does not push the
// other timers off.
const dashTimerNameMax = 170

// dashTimers draws the running timers over the streamed page along the foot at foot, and makes them
// the tap that opens Alarms & Timers. With no timer running it draws nothing.
func (r *renderer) dashTimers(s scene, foot int) {
	plan := r.planDashTimers(s, foot)
	if len(plan.chips) == 0 {
		return
	}
	r.drawNowPlayingTimers(plan)
}

// planDashTimers lays the running timers out in a row from the left, soonest first, as many as fit the
// room and then "+n" for the rest.
func (r *renderer) planDashTimers(s scene, foot int) nowPlayingTimersPlan {
	run := nowPlayingTimers(s)
	if len(run) == 0 {
		return nowPlayingTimersPlan{}
	}
	nameFace, timeFace, moreFace := r.micro, r.styleFace(true, 20), r.micro
	h := max(r.s(34), capHeight(timeFace)+r.s(14))
	ringD := r.s(18)
	strokeW := max(float64(r.s(3))-0.5, 2.0)
	padL, ringGap, wordGap, padR := r.s(11), r.s(8), r.s(9), r.s(14)
	gap, morePad := r.s(8), r.s(12)
	moreH := min(h, max(r.s(28), capHeight(moreFace)+r.s(12)))

	bottom := foot - r.s(12)
	top := bottom - h
	left := r.margin
	room := r.w*dashTimersWide/100 - left
	if room <= 0 || top < 0 {
		return nowPlayingTimersPlan{}
	}

	// chip is a chip's size with its name cut to fit maxName, or without one when that leaves none.
	chip := func(t timer.Countdown, maxName int) nowPlayingTimerChip {
		text := timer.LeftText(t.Left)
		w := padL + ringD + ringGap + r.width(timeFace, text) + padR
		c := nowPlayingTimerChip{timer: t, left: text, nameFace: nameFace, timeFace: timeFace, ringD: ringD,
			strokeW: strokeW, padL: padL, ringGap: ringGap, wordGap: wordGap}
		if avail := maxName; avail > 0 {
			if name := r.clipTo(nameFace, timerName(t), avail); r.width(nameFace, name) <= avail {
				c.name = name
				w += r.width(nameFace, name) + wordGap
			}
		}
		c.box = image.Rect(0, top, w, bottom)
		return c
	}
	moreText := func(n int) (string, int) {
		text := fmt.Sprintf("+%d", n)
		return text, r.width(moreFace, text) + 2*morePad
	}

	// The most chips that fit, each with the name it has room for; at least the soonest one.
	shown := min(len(run), maxTimerCards)
	var chips []nowPlayingTimerChip
	moreW, text := 0, ""
	for ; shown >= 1; shown-- {
		chips = chips[:0]
		used := 0
		for _, t := range run[:shown] {
			c := chip(t, r.s(dashTimerNameMax))
			chips = append(chips, c)
			used += c.box.Dx() + gap
		}
		used -= gap
		moreW, text = 0, ""
		if n := len(run) - shown; n > 0 {
			text, moreW = moreText(n)
			used += gap + moreW
		}
		if used <= room {
			break
		}
	}
	if shown == 0 {
		// Not even the soonest with its whole time: it takes what there is, without a name.
		chips = []nowPlayingTimerChip{chip(run[0], 0)}
		text, moreW = "", 0
		if n := len(run) - 1; n > 0 {
			text, moreW = moreText(n)
		}
	}

	plan := nowPlayingTimersPlan{gap: r.s(14)}
	x := left
	for _, c := range chips {
		c.box = image.Rect(x, top, x+c.box.Dx(), bottom)
		plan.chips = append(plan.chips, c)
		plan.bounds = plan.bounds.Union(c.box)
		x = c.box.Max.X + gap
	}
	if text != "" && x+moreW <= left+room {
		my := top + (h-moreH)/2
		plan.moreBox = image.Rect(x, my, x+moreW, my+moreH)
		plan.moreText, plan.moreFace = text, moreFace
		plan.bounds = plan.bounds.Union(plan.moreBox)
	}
	return plan
}
