//go:build spot

package display

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"log/slog"
	"time"
)

// The picture the Spot's bootloader shows (techo5-spot, logo/spot-boot-480.png).
//
//go:embed assets/spot-boot-480.png
var bootStillPNG []byte

// spotMark is where the mark is in that picture, and spotArcs its size to the arcs' (splash.k): the file's
// 290 pixels across are 246 here.
var spotMark = image.Rect(117, 134, 363, 352)

const spotArcs = 246.0 / 290 / 1.25

// BootStill draws the bootloader's picture on dst: what the screen shows from early in a start until the
// daemon draws (`techo5 tools boot-splash`, boot.sh).
func BootStill(dst *image.RGBA) {
	draw.Draw(dst, dst.Rect, image.NewUniform(color.Black), image.Point{}, draw.Src)
	drawBootMark(dst, bootStill())
}

func bootStill() image.Image {
	src, err := png.Decode(bytes.NewReader(bootStillPNG))
	if err != nil {
		slog.Error("decoding the boot picture failed", "err", err)
		return nil
	}
	return src
}

// drawBootMark draws src's mark, the rest of the picture being black, in the middle of dst.
func drawBootMark(dst *image.RGBA, src image.Image) {
	if src == nil {
		return
	}
	at := dst.Rect.Min.Add(dst.Rect.Size().Sub(src.Bounds().Size()).Div(2))
	r := spotMark.Inset(-2)
	draw.Draw(dst, r.Add(at), src, src.Bounds().Min.Add(r.Min), draw.Src)
}

// loadingFrame draws the mark with its arcs moving: at a start before the clock, and while an add-on
// starts up.
func loadingFrame(dst *image.RGBA) func(elapsed time.Duration) {
	src := bootStill()
	r := &paint{dst: dst, w: dst.Rect.Dx(), h: dst.Rect.Dy()}
	k := spotArcs * 1.25
	at := dst.Rect.Size().Sub(image.Pt(side, side)).Div(2)
	s := arcCenter{k: spotArcs, cx: float64(at.X+spotMark.Min.X) + (arcCenterX-19)*k, cy: float64(at.Y+spotMark.Min.Y) + (arcCenterY-13)*k}
	return func(elapsed time.Duration) {
		draw.Draw(dst, dst.Rect, image.NewUniform(color.Black), image.Point{}, draw.Src)
		r.arcs(s, elapsed)
		drawBootMark(dst, src)
	}
}

// startFor is how long the mark moves at a start, before the clock, and startEvery its pace.
const (
	startFor   = 3 * time.Second
	startEvery = 40 * time.Millisecond
)

// startSplash is the mark the boot left standing, moving for startFor from the first frame of the
// daemon's and never again: not after something else has been on the screen, nor when a restarted service
// runs the loop anew.
type startSplash struct {
	from time.Time
	done bool
	draw func(elapsed time.Duration)
}

// begin is every frame's start, whatever it goes on to show.
func (s *startSplash) begin(now time.Time) {
	if s.from.IsZero() {
		s.from = now
	}
}

// up is whether this frame is the mark's, free being that the plain clock is all there is to show.
func (s *startSplash) up(now time.Time, free bool) bool {
	if !free || now.Sub(s.from) >= startFor {
		s.done, s.draw = true, nil
	}
	return !s.done
}

// startFrame draws the moving mark in place of the clock, in its own colors under any skin.
func (d *Display) startFrame(now, began time.Time) time.Duration {
	if d.start.draw == nil {
		d.start.draw = loadingFrame(d.dev.Canvas())
	}
	d.start.draw(now.Sub(d.start.from))
	unskinned(d.dev, true)
	if err := d.dev.Present(); err != nil {
		slog.Warn("presenting the frame failed", "err", err)
	}
	for {
		select {
		case reply := <-d.shots:
			reply <- skinnedCopy(d.dev.Canvas(), true)
		default:
			return max(startEvery-time.Since(began), startEvery/8)
		}
	}
}
