//go:build !dot && !panel

package display

import (
	"image"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/screen"
)

const (
	// loadingFor is the longest the loading picture moves: a browser takes a few seconds, and an add-on
	// that never draws must not keep the cores busy.
	loadingFor = 15 * time.Second
	// loadingEvery is its pace. Slower than the splash's: the add-on is starting on the same cores.
	loadingEvery = 80 * time.Millisecond
)

// startLoading shows the loading picture on the panel dev just yielded. A variable, for tests.
var startLoading = func(dev *screen.Device) {
	if dev == nil {
		return
	}
	if show := dev.Waiting(); show != nil {
		go showLoading(show, dev.Canvas().Rect.Size())
	}
}

// showLoading puts TECHO5's mark on the panel while the add-on it was given to starts up, its arcs moving
// as at a start, until show refuses a frame (screen.Device.Waiting) or loadingFor is over.
func showLoading(show func(*image.RGBA) error, size image.Point) {
	dst := image.NewRGBA(image.Rectangle{Max: size})
	frame := loadingFrame(dst)
	for began := time.Now(); ; {
		at := time.Now()
		frame(at.Sub(began))
		if show(dst) != nil || !loadingMoves || at.Sub(began) >= loadingFor {
			return
		}
		time.Sleep(max(loadingEvery-time.Since(at), loadingEvery/4))
	}
}
