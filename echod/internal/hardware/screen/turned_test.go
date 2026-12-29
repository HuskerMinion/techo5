//go:build !dot && !panel && !spot

package screen

import (
	"encoding/binary"
	"image"
	"image/color"
	"testing"
)

// A panel turned over gets the rotated picture turned half a turn: the canvas's top left corner, which
// rotate puts at the panel's first row and last column, lands at its last row and first column, both
// from a canvas frame (rotate) and from a frame in the panel's layout (paintFrame).
func TestATurnedOverPanelIsTurnedWhole(t *testing.T) {
	if !rotated {
		t.Skip("this build's panel is not rotated")
	}
	defer func(v bool) { turnedOver = v }(turnedOver)
	const pw, ph = 4, 8 // the panel: portrait
	mk := func() *Device {
		d := &Device{panelW: pw, panelH: ph, line: pw * 4, pages: 1, shift: [4]uint{0, 8, 16, 24}}
		d.pageBytes = d.line * d.panelH
		d.mem = make([]byte, d.pageBytes)
		d.canvas = image.NewRGBA(image.Rect(0, 0, ph, pw))
		return d
	}
	at := func(d *Device, x, y int) uint32 {
		return binary.LittleEndian.Uint32(d.mem[y*d.line+x*4:])
	}
	red := color.RGBA{255, 0, 0, 255}
	want := uint32(0xff0000ff)

	for _, turned := range []bool{false, true} {
		turnedOver = turned
		d := mk()
		d.canvas.SetRGBA(0, 0, red)
		if err := d.Present(); err != nil {
			t.Fatal(err)
		}
		if err := d.Settle(); err != nil {
			t.Fatal(err)
		}
		x, y := pw-1, 0
		if turned {
			x, y = 0, ph-1
		}
		if got := at(d, x, y); got != want {
			t.Errorf("turned %v: canvas (0,0) not at panel (%d,%d): %08x", turned, x, y, got)
		}

		// A frame already in the panel's layout, its first pixel set.
		d = mk()
		frame := make([]byte, pw*ph*4)
		binary.LittleEndian.PutUint32(frame, want)
		if err := d.paintFrame(d.mem, 0, frame, image.Rectangle{}); err != nil {
			t.Fatal(err)
		}
		x, y = 0, 0
		if turned {
			x, y = pw-1, ph-1
		}
		if got := at(d, x, y); got != want {
			t.Errorf("turned %v: frame pixel (0,0) not at panel (%d,%d): %08x", turned, x, y, got)
		}
	}
}
