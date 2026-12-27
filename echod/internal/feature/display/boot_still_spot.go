//go:build spot

package display

import (
	"bytes"
	"context"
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
	s := &splash{k: spotArcs, cx: float64(spotMark.Min.X) + (arcCenterX-19)*k, cy: float64(spotMark.Min.Y) + (arcCenterY-13)*k}
	return func(elapsed time.Duration) {
		draw.Draw(dst, dst.Rect, image.NewUniform(color.Black), image.Point{}, draw.Src)
		r.arcs(s, elapsed)
		drawBootMark(dst, src)
	}
}

// startFor is how long the mark moves at a start, before the clock.
const startFor = 3 * time.Second

// startSplash moves the mark the boot left standing for startFor, then leaves the screen to the clock:
// sooner when something rings, and not at all on a dark screen.
func (d *Display) startSplash(ctx context.Context) {
	d.mu.Lock()
	on := d.on
	d.mu.Unlock()
	if d.dev == nil || !on {
		return
	}
	playStart(ctx, d.dev.Canvas(), d.dev.Present, func() bool { return ringingNow(time.Now()).any() })
}

func playStart(ctx context.Context, dst *image.RGBA, show func() error, ringing func() bool) {
	frame := loadingFrame(dst)
	for began := time.Now(); time.Since(began) < startFor && ctx.Err() == nil && !ringing(); {
		at := time.Now()
		frame(at.Sub(began))
		if show() != nil {
			return
		}
		time.Sleep(max(loadingEvery/2-time.Since(at), loadingEvery/8))
	}
}
