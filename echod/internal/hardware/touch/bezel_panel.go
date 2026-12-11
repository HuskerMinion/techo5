//go:build panel

package touch

import (
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
)

// A tablet stood on end draws most pages on a band across its canvas, with a band of plain color above
// and below (hardware/screen portrait_panel.go, docs/panel-portrait-plan.md). The app sends touches in
// the canvas's pixels; the page wants them in its own, as on a tablet lying on its side. So the display
// says where the frame it last drew sits in the canvas (SetFrame), and every touch is moved by that
// much as it is read.
//
// The two bands are the page's bezel, as the plastic around an Echo's glass is: a finger that comes
// down in one is nothing until it moves onto the page, and is then a finger that came down at the
// page's edge, so a swipe in from the top or the foot works from the band as it does from an Echo's
// bezel. A finger that comes down and lifts in a band is a tap on the bezel (BandTap): it lights a
// dark screen and does nothing else. A finger that leaves the page for a band stays at the page's edge.

// BandTap fires for a finger that came down in a band and lifted without having moved onto the page,
// on the reader's goroutine: listeners must not block.
var BandTap hook.Hook[struct{}]

// frame is where the page is in the canvas, packed for one atomic word: its first row, and its height
// (0 for the whole canvas, before the display has said).
var frame atomic.Uint64

// SetFrame says where the frame the display last drew sits in the app's canvas: top rows down, h rows
// tall. The whole canvas is 0 and its height. It takes hold with the next finger that comes down while
// no other is: fingers already down keep the frame they came down on, so a page that changes shape
// under a finger does not move the touch.
func SetFrame(top, h int) {
	frame.Store(uint64(uint32(max(top, 0)))<<32 | uint64(uint32(max(h, 0))))
}

// pageFrame is a page's place in the canvas.
type pageFrame struct{ top, h int }

func frameNow() pageFrame {
	v := frame.Load()
	return pageFrame{top: int(v >> 32), h: int(uint32(v))}
}

// bezel moves the app's touches into the page's frame and keeps the bands' fingers back.
type bezel struct {
	at   pageFrame   // the frame the fingers down now came down on
	down map[int]int // each pointer that is down: onPage or one of the two bands
}

const (
	onPage    = iota // reported: its touches go on, moved into the page's frame
	bandAbove        // came down above the page, not reported yet
	bandBelow        // came down below it
)

// take is one touch from the app, with the frame as it is now: what to report of it in the page's own
// frame (nothing, the touch itself, or a touch down at the page's edge and then the move that brought
// it there), and whether it was a tap that stayed in a band.
func (b *bezel) take(t panelscreen.Touch, now pageFrame) (out []panelscreen.Touch, bandTap bool) {
	if len(b.down) == 0 {
		b.at = now
	}
	if b.down == nil {
		b.down = map[int]int{}
	}
	y := t.Y - b.at.top
	// Where the touch is: on the page, or in which band. A frame of no height is the whole canvas.
	where := onPage
	if b.at.h > 0 {
		switch {
		case y < 0:
			where = bandAbove
		case y >= b.at.h:
			where = bandBelow
		}
	}
	pin := func(y int) int {
		if b.at.h > 0 {
			return min(max(y, 0), b.at.h-1)
		}
		return y
	}
	state, isDown := b.down[t.Pointer]
	switch t.Action {
	case panelscreen.Down:
		if isDown && state == onPage {
			// Down again without an up in between (the app lost one): the old finger is let go first.
			out = append(out, panelscreen.Touch{Action: panelscreen.Up, Pointer: t.Pointer, X: t.X, Y: pin(y)})
		}
		b.down[t.Pointer] = where
		if where == onPage {
			out = append(out, panelscreen.Touch{Action: panelscreen.Down, Pointer: t.Pointer, X: t.X, Y: y})
		}
	case panelscreen.Move:
		switch {
		case !isDown:
		case state == onPage:
			out = append(out, panelscreen.Touch{Action: panelscreen.Move, Pointer: t.Pointer, X: t.X, Y: pin(y)})
		case where == onPage:
			// Out of its band and onto the page: it came down at the page's edge on that side.
			edge := 0
			if state == bandBelow {
				edge = b.at.h - 1
			}
			b.down[t.Pointer] = onPage
			out = append(out,
				panelscreen.Touch{Action: panelscreen.Down, Pointer: t.Pointer, X: t.X, Y: edge},
				panelscreen.Touch{Action: panelscreen.Move, Pointer: t.Pointer, X: t.X, Y: y})
		}
	case panelscreen.Up:
		if isDown {
			delete(b.down, t.Pointer)
			if state == onPage {
				out = append(out, panelscreen.Touch{Action: panelscreen.Up, Pointer: t.Pointer, X: t.X, Y: pin(y)})
			} else {
				bandTap = true
			}
		}
	}
	return out, bandTap
}
