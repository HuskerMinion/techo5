//go:build !dot && !spot

package display

import (
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// picturesAlone: the Show moves the weather over a picture, or its fade, alone between its whole frames, so
// it has to know that nothing else was drawn there.
const picturesAlone = true

// picturesAgain is a frame that only moves the weather and the fades: the pictures drawn again as they are
// at now, and over what goes over the page anywhere on them. It says whether it could. The weather keeps
// its own pace beside a fade's faster one.
func (r *paint) picturesAgain(now time.Time, over func()) bool {
	w := &r.picSky
	if !w.moving || w.screen != r.dst.Rect {
		return false
	}
	sky := !w.fading() || now.Sub(w.seen) >= artFxFrame
	if sky {
		w.advance(now)
	}
	w.now = now
	left := w.drawn[:0]
	for _, k := range w.drawn {
		if k.fade == nil && !sky {
			left = append(left, k)
			continue
		}
		if f := k.fade; f != nil {
			to := f.to
			if !f.step(now) {
				// This frame is the new picture as it is, and where the last one stood out beside it, what
				// the new one has there.
				k.fade = nil
				if f.framed {
					xfade.Draw(r.dst, k.frame.Min, to, to, 256)
				}
			}
		}
		r.clipped(k.clip, func() {
			if k.card {
				r.cardFace(k.frame, k.p, k.fade)
			} else {
				r.pictureFace(k.frame, k.pic, k.p, k.pal, k.fade)
			}
			over()
		})
		if k.weather || k.fade != nil {
			left = append(left, k)
		}
	}
	clear(w.drawn[len(left):])
	w.drawn, w.moving = left, len(left) > 0
	return true
}
