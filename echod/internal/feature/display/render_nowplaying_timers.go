//go:build !dot && !spot

package display

import (
	"cmp"
	"fmt"
	"image"
	"image/color"
	"slices"
	"strings"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/feature/timer"
)

// nowPlayingTimers returns the running timers with time remaining, ordered soonest first.
// Paused timers and timers at zero are left out; ringing takes over once a timer reaches zero.
func nowPlayingTimers(s scene) []timer.Countdown {
	run := runningTimers(s)
	out := make([]timer.Countdown, 0, len(run))
	for _, t := range run {
		if t.Left > 0 {
			out = append(out, t)
		}
	}
	slices.SortStableFunc(out, func(a, b timer.Countdown) int {
		return cmp.Compare(a.Left, b.Left)
	})
	return out
}

// nowPlayingTimerChip is one laid-out timer pill on the Now Playing screen.
type nowPlayingTimerChip struct {
	timer    timer.Countdown
	box      image.Rectangle
	name     string
	left     string
	nameFace font.Face
	timeFace font.Face
	ringD    int
	strokeW  float64
	padL     int
	ringGap  int
	wordGap  int
}

// nowPlayingTimersPlan holds the planned timer chips and optional overflow pill for one Now Playing
// frame, so the label row can leave room before drawing and drawNowPlayingTimers can paint the stack.
type nowPlayingTimersPlan struct {
	chips    []nowPlayingTimerChip
	moreBox  image.Rectangle
	moreText string
	moreFace font.Face
	bounds   image.Rectangle
	gap      int
	night    bool // drawn in the night's red (dash_timers.go)
}

// clearX returns the rightmost x coordinate left-aligned text in the vertical band [y0, y1] may
// reach without touching any timer chip or overflow pill, or 0 if no chip sits in that band.
func (p nowPlayingTimersPlan) clearX(y0, y1 int) int {
	if len(p.chips) == 0 {
		return 0
	}
	left := 0
	check := func(b image.Rectangle) {
		if b.Empty() || b.Max.Y <= y0 || b.Min.Y >= y1 {
			return
		}
		if left == 0 || b.Min.X < left {
			left = b.Min.X
		}
	}
	for _, c := range p.chips {
		check(c.box)
	}
	check(p.moreBox)
	if left == 0 {
		return 0
	}
	return max(left-p.gap, 0)
}

// planNowPlayingTimers lays out running timer chips top-right under the corner clock and date.
// The soonest timer sits first and slightly larger; additional timers stack below it, capped to the
// room above the track title, artwork, or bottom controls with a "+N more" pill when capped.
func (r *renderer) planNowPlayingTimers(s scene, modern, hasSeekBar bool) nowPlayingTimersPlan {
	run := nowPlayingTimers(s)
	if len(run) == 0 {
		return nowPlayingTimersPlan{}
	}

	dateBase := r.margin + r.s(26) + r.grownForText(r.s(28))
	top := dateBase + r.tiny.Metrics().Descent.Ceil() + r.s(8)
	if !modern && hasSeekBar {
		// Keep chips strictly below the classic seek bar's touch reach (labelRow mid = r.s(141),
		// seekReach = r.s(16)) so chips never overlap the bar or intercept drags on it.
		top = max(top, r.s(166))
	}

	right := r.w - r.margin
	maxW := r.w * 42 / 100
	var limit int
	if modern {
		_, details := r.modernMusicLayout()
		maxW = min(maxW, details.Dx())
		middle := r.h / 2
		_, play, _ := r.musicButtons(true)
		limit = play.Min.Y - r.s(12)
		if s.musicPosition.Dur > 0 {
			limit = min(limit, middle+r.s(72)-r.s(seekReach)-r.s(8))
		}
		if r.tallerBy() > 0 {
			// On taller screens (Show 8, Skylight, Panel), stay strictly above the unshifted track title.
			limit = min(limit, middle-r.s(69)-capHeight(r.title)-r.s(2))
		}
	} else {
		// Stay strictly above the classic footer and any optional seek or speed controls.
		limit = r.doneButton().Min.Y - r.s(14)
		if s.seek {
			_, fwd := r.seekButtons(false)
			limit = min(limit, fwd.Min.Y-r.s(12))
		}
		if s.spoken {
			sp := r.speedButton(speedWord(s.speed), s.libraryWord, false)
			limit = min(limit, sp.Min.Y-r.s(12))
		}
	}

	avail := limit - top
	if avail <= 0 || maxW <= 0 {
		return nowPlayingTimersPlan{}
	}

	// Primary (soonest) chip metrics and secondary chip metrics.
	name0 := r.faces().sub
	time0 := r.styleFace(true, 24)
	h0 := max(r.s(40), capHeight(time0)+r.s(16))
	ring0 := r.s(21)
	stroke0 := max(float64(r.s(3)), 2.5)
	padL0, ringGap0, wordGap0, padR0 := r.s(12), r.s(9), r.s(10), r.s(15)

	nameSub := r.micro
	timeSub := r.styleFace(true, 20)
	hSub := max(r.s(34), capHeight(timeSub)+r.s(14))
	ringSub := r.s(18)
	strokeSub := max(float64(r.s(3))-0.5, 2.0)
	padLSub, ringGapSub, wordGapSub, padRSub := r.s(11), r.s(8), r.s(9), r.s(14)

	moreFace := r.micro
	moreH := max(r.s(28), capHeight(moreFace)+r.s(12))
	morePad := r.s(12)
	gap := r.s(8)

	if h0 > avail {
		// Tighten the primary pill to fit tight bands (e.g. taller fonts or larger text sizes)
		// rather than hiding running timers altogether.
		if avail < r.s(20) {
			return nowPlayingTimersPlan{}
		}
		h0 = avail
		if capHeight(time0)+r.s(6) > h0 {
			time0 = r.pxFace(true, max(h0-r.s(6), r.s(12)))
		}
		if capHeight(name0)+r.s(6) > h0 {
			name0 = r.pxFace(false, max(h0-r.s(6), r.s(12)))
		}
		ring0 = min(ring0, max(h0-r.s(10), r.s(10)))
	}
	if moreH > h0 {
		moreH = h0
		if capHeight(moreFace)+r.s(6) > moreH {
			moreFace = r.pxFace(false, max(moreH-r.s(6), r.s(10)))
		}
	}

	maxChips := maxTimerCards
	if modern && r.tallerBy() == 0 {
		maxChips = 1
	}

	shown := 0
	inlineMore := false
	for k := min(len(run), maxChips); k >= 1; k-- {
		need := h0 + (k-1)*(gap+hSub)
		if k < len(run) {
			need += gap + moreH
		}
		if need <= avail {
			shown = k
			break
		}
	}
	if shown == 0 {
		// Room for the soonest chip only: place "+N more" inline on taller screens; on Show 5 it
		// always sits on its own row under the chip.
		shown = 1
		inlineMore = len(run) > 1 && r.tallerBy() > 0
	}

	more := len(run) - shown
	moreText := ""
	moreW := 0
	if more > 0 {
		moreText = strings.TrimSpace(fmt.Sprintf(tr("d_more"), more))
		if availMore := maxW - 2*morePad; availMore > 0 {
			moreText = r.clipTo(moreFace, moreText, availMore)
		}
		moreW = min(r.width(moreFace, moreText)+2*morePad, maxW)
	}

	buildChip := func(t timer.Countdown, primary bool, y, chipMaxW int) nowPlayingTimerChip {
		nf, tf, h, ringD, strokeW := nameSub, timeSub, hSub, ringSub, strokeSub
		padL, ringGap, wordGap, padR := padLSub, ringGapSub, wordGapSub, padRSub
		if primary {
			nf, tf, h, ringD, strokeW = name0, time0, h0, ring0, stroke0
			padL, ringGap, wordGap, padR = padL0, ringGap0, wordGap0, padR0
		}
		left := timer.LeftText(t.Left)
		timeW := r.width(tf, left)
		fixedW := padL + ringD + ringGap + timeW + padR
		name := ""
		nameW := 0
		if availName := chipMaxW - fixedW - wordGap; availName > 0 {
			cand := r.clipTo(nf, timerName(t), availName)
			if cw := r.width(nf, cand); cw <= availName {
				name, nameW = cand, cw
			}
		}
		w := fixedW
		if name != "" {
			w += nameW + wordGap
		}
		w = min(w, chipMaxW)
		return nowPlayingTimerChip{
			timer:    t,
			box:      image.Rect(right-w, y, right, y+h),
			name:     name,
			left:     left,
			nameFace: nf,
			timeFace: tf,
			ringD:    ringD,
			strokeW:  strokeW,
			padL:     padL,
			ringGap:  ringGap,
			wordGap:  wordGap,
		}
	}

	plan := nowPlayingTimersPlan{
		chips: make([]nowPlayingTimerChip, 0, shown),
		gap:   r.s(14),
	}

	y := top
	for i := range shown {
		chipMaxW := maxW
		if i == 0 && inlineMore && moreW > 0 {
			if rem := maxW - moreW - gap; rem > 0 {
				chipMaxW = rem
			} else {
				inlineMore = false
			}
		}
		c := buildChip(run[i], i == 0, y, chipMaxW)
		plan.chips = append(plan.chips, c)
		plan.bounds = plan.bounds.Union(c.box)
		y = c.box.Max.Y + gap
	}

	if more > 0 {
		plan.moreText = moreText
		plan.moreFace = moreFace
		if inlineMore {
			c0 := plan.chips[0].box
			my := c0.Min.Y + (c0.Dy()-moreH)/2
			mx := c0.Min.X - gap
			plan.moreBox = image.Rect(max(mx-moreW, right-maxW), my, mx, my+moreH)
			plan.bounds = plan.bounds.Union(plan.moreBox)
		} else if y+moreH <= limit {
			plan.moreBox = image.Rect(right-moreW, y, right, y+moreH)
			plan.bounds = plan.bounds.Union(plan.moreBox)
		}
	}

	return plan
}

// drawNowPlayingTimers paints the planned timer chips and registers their combined tap region so
// tapping any chip opens Alarms & Timers, matching the clock face.
func (r *renderer) drawNowPlayingTimers(plan nowPlayingTimersPlan) {
	if len(plan.chips) == 0 {
		return
	}

	bg := surface(2)
	if !dark() {
		bg = surface(4)
	}
	border := lerp(ember, dim, 0.45)
	track := lerp(ember, dim, 0.35)
	nameCol, timeCol, doneCol := lerp(dim, cream, 0.6), cream, amber
	if plan.night {
		bg = color.RGBA{0, 0, 0, 0xff}
		border, track = nightTone(border), nightTone(track)
		nameCol, timeCol, doneCol = nightTone(nameCol), nightTone(timeCol), nightTone(doneCol)
	}
	pressPad := r.s(3)

	for _, c := range plan.chips {
		on := r.press.on && r.press.at.In(c.box.Inset(-pressPad))
		fill := r.pressTinted(on, bg, timeCol)
		rad := float64(c.box.Dy()) / 2
		r.roundFill(c.box, rad, fill, fill)
		r.roundStroke(c.box, rad, r.sk(), border)

		cx := float64(c.box.Min.X+c.padL) + float64(c.ringD)/2
		cy := float64(c.box.Min.Y+c.box.Max.Y) / 2
		ringRad := float64(c.ringD)/2 - c.strokeW/2
		r.arcBand(cx, cy, ringRad, c.strokeW, 0, 360, track)
		done := 0.0
		if c.timer.Total > 0 {
			done = 1 - timerFrac(c.timer)
		}
		if done > 0 {
			r.arcBand(cx, cy, ringRad, c.strokeW, 0, 360*done, doneCol)
		}

		base := (c.box.Min.Y+c.box.Max.Y)/2 + capHeight(c.timeFace)/2
		x := c.box.Min.X + c.padL + c.ringD + c.ringGap
		if c.name != "" {
			r.text(c.nameFace, c.name, x, base, nameCol)
			x += r.width(c.nameFace, c.name) + c.wordGap
		}
		r.text(c.timeFace, c.left, x, base, timeCol)
	}

	if !plan.moreBox.Empty() {
		on := r.press.on && r.press.at.In(plan.moreBox.Inset(-pressPad))
		fill := r.pressTinted(on, bg, timeCol)
		rad := float64(plan.moreBox.Dy()) / 2
		r.roundFill(plan.moreBox, rad, fill, fill)
		r.roundStroke(plan.moreBox, rad, r.sk(), border)
		mx := plan.moreBox.Min.X + (plan.moreBox.Dx()-r.width(plan.moreFace, plan.moreText))/2
		my := (plan.moreBox.Min.Y+plan.moreBox.Max.Y)/2 + capHeight(plan.moreFace)/2
		r.text(plan.moreFace, plan.moreText, mx, my, nameCol)
	}

	r.setTimersAt(plan.bounds.Inset(-r.s(8)))
}
