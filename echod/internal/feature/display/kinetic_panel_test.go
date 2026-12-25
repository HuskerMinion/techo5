//go:build panel

package display

import (
	"image"
	"testing"
	"time"
)

// A thrown list stops when the renderer it was thrown on is swapped (a Panel turned): its limit is the
// old renderer's, which is no longer asked, and never read while the swap is under way.
func TestFlingStopsWhenTheRendererChanges(t *testing.T) {
	d := &Display{poke: make(chan struct{}, 1)}
	d.setRenderer(newRenderer(image.NewRGBA(image.Rect(0, 0, 8, 8))))
	field := 0
	asked := make(chan struct{}, 1000)
	most := func() int { asked <- struct{}{}; return 100000 }
	rendererHold()
	d.fling(&field, most, 0, flingTop)
	rendererLet()
	<-asked // moving
	d.setRenderer(newRenderer(image.NewRGBA(image.Rect(0, 0, 8, 8))))
	time.Sleep(3 * flingTick)
	for len(asked) > 0 {
		<-asked
	}
	time.Sleep(5 * flingTick)
	if n := len(asked); n > 0 {
		t.Errorf("the throw asked the old renderer's limit %d more times after the swap", n)
	}
	d.kinHalt()
}
