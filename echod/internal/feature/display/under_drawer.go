//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"time"
)

// The drawer comes in over the page and dims it, and every step of a finger scrolling the drawer drew
// the page under it again: on a Show 5 1st gen the weather clock, its panels and its moving sky, a
// fifth of each frame while the drawer lagged the finger (/run/techo5/profile). While the drawer is
// up, the page under it is kept as it was last drawn and put back, and drawn afresh at most every
// underFor: dimmed and half covered, what moves on it (the sky, a photo changing) can wait that long,
// and the time is never older than that. Taps on the page are the drawer's while it is up (drawer
// starts its zones over), so the page's own are not missed.

// underFor is how long the page kept under the drawer is put back before it is drawn again, and
// underDim how much the drawer dims the page: it is kept dimmed, so the dimming is not done again each
// frame either.
const (
	underFor = time.Second
	underDim = 0.55
)

// While a finger moves the drawer's list (or throws it), drawing the page under it again each
// underFor was a frame of 150 to 190 ms each second on a Smart Display 8 (the clock with its weather
// and the music strip, against about 50 for a frame of the list alone): a jolt every second, the
// most visible thing about the scroll. While the list has moved within underStill, the page is kept
// for up to underMoving instead.
const (
	underStill  = 400 * time.Millisecond
	underMoving = 10 * time.Second
)

// underKept is the page under the drawer as it was last drawn, when, and what it was drawn for; and
// where the drawer's lists were at the last frame, and when they last moved.
type underKept struct {
	pix     []byte
	at      time.Time
	key     string
	scrolls [2]int
	moved   time.Time
}

// underDrawer draws the page with page, or, under the drawer, puts back the page kept from a frame
// under underFor ago that was drawn for the same page.
func (r *renderer) underDrawer(s scene, page func()) {
	if !s.showDrawer {
		page()
		return
	}
	key := underKey(s, r.dst.Rect)
	r.underDimmed = true // drawer leaves the page as it is put back
	if scrolls := [2]int{s.drawerScroll, s.pickScroll}; scrolls != r.under.scrolls {
		r.under.scrolls, r.under.moved = scrolls, s.now
	}
	keep := underFor
	if !s.now.Before(r.under.moved) && s.now.Sub(r.under.moved) < underStill {
		keep = underMoving
	}
	if r.under.key == key && len(r.under.pix) == len(r.dst.Pix) && !s.now.Before(r.under.at) && s.now.Sub(r.under.at) < keep {
		copy(r.dst.Pix, r.under.pix)
		return
	}
	page()
	r.dimAll(underDim)
	r.under.pix, r.under.at, r.under.key = append(r.under.pix[:0], r.dst.Pix...), s.now, key
}

// underKey is what the page under the drawer is drawn for, beyond the time: which page it is, the
// screen's size, and the look it is drawn in.
func underKey(s scene, screen image.Rectangle) string {
	return fmt.Sprintf("%v|%s|%v|%v|%p|%p|%v|%s|%v", screen, s.phase, s.showDash, s.nowPlaying, s.slideshow,
		s.slideshowScreensaver, s.sunrise > 0, skin(), dark())
}
