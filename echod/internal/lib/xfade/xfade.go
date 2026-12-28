// Package xfade is the cross-fade from one picture to the next: the slideshow's photos, and a dashboard
// card's picture that changed.
package xfade

import (
	"image"
	"runtime"
	"sync"
	"time"
)

// Time is how long a picture takes to fade in over the last one; Frame is how often the display should
// redraw while it does: about 30 steps a second, which reads as a smooth blend (at 80 ms, 12 a second,
// the steps showed).
const (
	Time  = 900 * time.Millisecond
	Frame = 33 * time.Millisecond
)

// Weight is how much of the new picture there is at t, which runs 0 (all old) to 1 (all new), in 256ths.
func Weight(t float64) uint32 {
	t = min(max(t, 0), 1)
	t = t * t * (3 - 2*t) // eased: starts and ends gently, so neither picture seems to jump
	return uint32(t*256 + 0.5)
}

// least is the fewest bytes worth sharing between the cores.
const least = 1 << 16

// Pix sets dst to a*(256-w)/256 + b*w/256, byte by byte, in fixed point, split over the cores:
// a 1280×800 frame is 4 MB, which one 32-bit core took tens of milliseconds over in floating point.
func Pix(dst, a, b []byte, w uint32) {
	n := len(dst)
	parts := min(runtime.NumCPU(), 4)
	if parts < 2 || n < least {
		blend(dst, a, b, w)
		return
	}
	var wg sync.WaitGroup
	step := (n/parts + 3) &^ 3
	for lo := 0; lo < n; lo += step {
		hi := min(lo+step, n)
		wg.Add(1)
		go func() {
			defer wg.Done()
			blend(dst[lo:hi], a[lo:hi], b[lo:hi], w)
		}()
	}
	wg.Wait()
}

// Draw blends a into b by w as Pix does, straight onto dst with their corner at at, and only where dst is.
// a and b are the same size.
func Draw(dst *image.RGBA, at image.Point, a, b *image.RGBA, w uint32) {
	in := image.Rectangle{Min: at, Max: at.Add(a.Rect.Size())}.Intersect(dst.Rect)
	if in.Empty() {
		return
	}
	n := 4 * in.Dx()
	rows := func(y0, y1 int) {
		for y := y0; y < y1; y++ {
			p := image.Pt(in.Min.X, y).Sub(at)
			d, i, j := dst.PixOffset(in.Min.X, y), a.PixOffset(a.Rect.Min.X+p.X, a.Rect.Min.Y+p.Y), b.PixOffset(b.Rect.Min.X+p.X, b.Rect.Min.Y+p.Y)
			blend(dst.Pix[d:d+n], a.Pix[i:i+n], b.Pix[j:j+n], w)
		}
	}
	parts := min(runtime.NumCPU(), 4)
	if parts < 2 || n*in.Dy() < least {
		rows(in.Min.Y, in.Max.Y)
		return
	}
	var wg sync.WaitGroup
	step := in.Dy()/parts + 1
	for y := in.Min.Y; y < in.Max.Y; y += step {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rows(y, min(y+step, in.Max.Y))
		}()
	}
	wg.Wait()
}

func blend(dst, a, b []byte, w uint32) {
	iw := 256 - w
	a, b = a[:len(dst)], b[:len(dst)]
	for i := range dst {
		dst[i] = byte((uint32(a[i])*iw + uint32(b[i])*w) >> 8)
	}
}
