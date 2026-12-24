//go:build !dot

package display

import (
	"fmt"
	"image"
	"log/slog"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// Longer listening on the screen (feature/voice/longer.go, listen1): the device waits up to a minute and
// a half for the next thing said to an add-on, so the page is left alone, whatever the turn screen is,
// and a sign of the device's own says whose it is and how long is left. It is drawn over everything,
// and a tap on it ends the listening.

// longerView is the sign: the add-on, and the whole seconds left. None for the zero value.
type longerView struct {
	addon string
	left  int
}

func (l longerView) up() bool { return l.addon != "" }

// time is what is left, as a clock shows it.
func (l longerView) time() string { return fmt.Sprintf("%d:%02d", l.left/60, l.left%60) }

// longerOf is the sign for a conversation's state: while nobody has spoken yet.
func longerOf(v voice.State, now time.Time) longerView {
	if v.Longer == "" || v.Until.IsZero() || v.Phase != "listening" {
		return longerView{}
	}
	return longerView{addon: v.Longer, left: max(int((v.Until.Sub(now)+time.Second-1)/time.Second), 0)}
}

// longerScene is turnScene for a turn of longer listening, ok false for any other: over the page that is
// up, with its words. While it only waits, nothing but its light and sign, no picture over the page.
func (d *Display) longerScene(phase, heard, reply, failed string) (cue, page, h, r string, turnOver, ok bool) {
	d.mu.Lock()
	longer, waiting := d.view.Longer != "", !d.view.Until.IsZero() && d.view.Phase == "listening"
	inTurn := d.addonPageInTurnLocked() && !d.addon.answer
	d.mu.Unlock()
	if !longer || phase == "idle" || phase == "" {
		return "", "", "", "", false, false
	}
	cue, page, h, r = cueFailed(phase, heard, reply, failed, true)
	return cue, page, h, r, inTurn && !waiting && cue != "", true
}

// addonKeeps is whether add-on id's page stays under every turn (addonUI.keeps). Not under Display.mu.
func addonKeeps(id string) bool {
	h := addonHost()
	return h != nil && h.ListensLonger(id)
}

// endLonger ends the turn, for a tap on the sign; a variable for the tests.
var endLonger = func() { voice.Get().Cancel() }

// longerTap is a tap on the sign: the device stops listening.
func (d *Display) longerTap(g touch.Gesture) bool {
	if g.Kind != touch.Tap || d.r == nil || !d.r.longerTapped(image.Pt(g.X, g.Y)) {
		return false
	}
	slog.Info("longer listening ended by a tap")
	endLonger()
	d.wake()
	return true
}

func (r *paint) setLongerAt(b image.Rectangle) {
	r.zmu.Lock()
	r.longerAt = b
	r.zmu.Unlock()
}

func (r *paint) longerTapped(p image.Point) bool {
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return !r.longerAt.Empty() && p.In(r.longerAt)
}
