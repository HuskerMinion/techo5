//go:build panel

package screen

import (
	"image"
	"image/color"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen"
	"github.com/HuskerMinion/techo5/echod/internal/lib/panelscreen/panelfake"
)

// The band is as wide as the canvas and the tablet's landscape shape, in the middle; a canvas no
// taller than it is wide has none.
func TestTheBandIsTheLandscapeShapeInTheMiddle(t *testing.T) {
	for _, c := range []struct {
		w, h int
		want image.Rectangle
	}{
		{800, 1280, image.Rect(0, 390, 800, 890)},
		{768, 1280, image.Rect(0, 410, 768, 870)},
		{600, 1024, image.Rect(0, 336, 600, 687)},
		{480, 800, image.Rect(0, 256, 480, 544)},
		{1280, 800, image.Rect(0, 0, 1280, 800)},
		{800, 800, image.Rect(0, 0, 800, 800)},
	} {
		if got := Band(c.w, c.h); got != c.want {
			t.Errorf("Band(%d, %d) = %v, want %v", c.w, c.h, got, c.want)
		}
	}
}

func fill(img *image.RGBA, c color.RGBA) {
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
}

// at is the pixel of a whole-canvas frame.
func at(f panelfake.Frame, x, y int) color.RGBA {
	i := (y*f.W + x) * 4
	return color.RGBA{f.Pix[i], f.Pix[i+1], f.Pix[i+2], f.Pix[i+3]}
}

// A tablet stood on end: pages are drawn on the band, the app is sent the band in the middle of its
// canvas with the bands' color above and below, a tall page is drawn on the whole of it, and the band
// comes back with its bands filled again.
func TestAPortraitCanvasShowsTheBandBetweenItsBands(t *testing.T) {
	app := panelfake.Start(t, 240, 384)
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if !d.Portrait() {
		t.Fatal("an 240x384 canvas is not portrait")
	}
	if w, h := d.Size(); w != 240 || h != 150 {
		t.Fatalf("pages are drawn at %dx%d, want the 240x150 band", w, h)
	}
	if w, h := d.Surface(); w != 240 || h != 384 {
		t.Fatalf("the surface is %dx%d, want 240x384", w, h)
	}
	if top, h := d.Frame(); top != 117 || h != 150 {
		t.Fatalf("the band is at row %d, %d tall; want 117, 150", top, h)
	}
	page, ground := color.RGBA{10, 20, 30, 255}, color.RGBA{0x2a, 0x1e, 0x14, 255}
	fill(d.Canvas(), page)
	d.SetBands(ground, color.RGBA{1, 2, 3, 255})
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	f := app.Next(t)
	if f.X != 0 || f.Y != 0 || f.W != 240 || f.H != 384 {
		t.Fatalf("the first frame is %+v, want the whole 240x384 canvas", image.Rect(f.X, f.Y, f.X+f.W, f.Y+f.H))
	}
	for _, c := range []struct {
		y    int
		want color.RGBA
	}{{0, ground}, {116, ground}, {117, page}, {266, page}, {267, ground}, {383, ground}} {
		if got := at(f, 120, c.y); got != c.want {
			t.Errorf("row %d is %v, want %v", c.y, got, c.want)
		}
	}

	// A frame that goes out through the skin's filter has its bands in the color the filter shows.
	d.SetFilter("test", func(row []byte, _ int) {
		for i := 0; i < len(row); i += 4 {
			row[i] = 200
		}
	})
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	f = app.Next(t)
	if f.Y != 0 || f.H != 384 {
		t.Fatalf("the filtered frame changed rows %d to %d, want all of them", f.Y, f.Y+f.H)
	}
	if got := at(f, 120-f.X, 0); got != (color.RGBA{1, 2, 3, 255}) {
		t.Errorf("a band under the filter is %v, want the skinned color", got)
	}
	if got := at(f, 120-f.X, 190); got != (color.RGBA{200, 20, 30, 255}) {
		t.Errorf("the band's page under the filter is %v", got)
	}
	d.SetFilter("", nil)

	// The tall page: the whole canvas is what is drawn on, and what goes out.
	if !d.SetTall(true) || d.SetTall(true) {
		t.Fatal("SetTall(true) did not report the change once")
	}
	if w, h := d.Size(); w != 240 || h != 384 {
		t.Fatalf("a tall page is drawn at %dx%d, want 240x384", w, h)
	}
	if top, h := d.Frame(); top != 0 || h != 384 {
		t.Fatalf("a tall page's frame is at %d, %d tall", top, h)
	}
	tall := color.RGBA{90, 80, 70, 255}
	fill(d.Canvas(), tall)
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	f = app.Next(t)
	if f.Y != 0 || f.H != 384 || at(f, 0, 0) != tall || at(f, 0, 383) != tall {
		t.Fatalf("the tall page did not go out over the whole canvas: rows %d to %d", f.Y, f.Y+f.H)
	}

	// Back to the band: the bands the tall page was drawn over are filled again.
	if !d.SetTall(false) {
		t.Fatal("SetTall(false) reported no change")
	}
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	f = app.Next(t)
	if f.Y != 0 || f.H != 384 || at(f, 0, 0) != ground || at(f, 0, 190) != page || at(f, 0, 383) != ground {
		t.Fatal("the band did not come back between its bands")
	}
	// Nothing changed: nothing is sent.
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	select {
	case f := <-app.Frames:
		t.Fatalf("a frame went out with nothing changed: %dx%d", f.W, f.H)
	default:
	}
}

// A tablet turned: the app ends the connection and says the other shape in the next one's hello. Refit
// makes the canvas again, and a frame drawn for the old shape is never sent to the new connection.
func TestATurnedTabletGetsANewCanvas(t *testing.T) {
	app := panelfake.Start(t, 384, 240)
	d, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if d.Portrait() {
		t.Fatal("a 384x240 canvas is portrait")
	}
	if d.SetTall(true) {
		t.Fatal("a landscape canvas went tall")
	}
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	if f := app.Next(t); f.W != 384 || f.H != 240 {
		t.Fatalf("first frame %dx%d", f.W, f.H)
	}
	if d.Refit(false) {
		t.Fatal("Refit made a new canvas with nothing changed")
	}

	app.Turn(240, 384)
	// The touchscreen's reader finds the connection gone; here it is dropped by hand.
	told := 0
	panelscreen.OnDrop(func() { told++ })
	defer panelscreen.OnDrop(nil)
	panelscreen.Drop(panelscreen.Current())
	if told != 1 {
		t.Fatalf("the drop was told %d times, want once", told)
	}
	if d.Refit(false) {
		t.Fatal("Refit without dialing made a canvas with no app connected")
	}

	// The connection made behind the display's back (the touchscreen's start): the old frame stays here.
	stale := 0
	d.OnStale(func() { stale++ })
	if _, err := panelscreen.Get(); err != nil {
		t.Fatal(err)
	}
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	if stale != 1 {
		t.Fatalf("Present told the display %d times that the canvas is stale, want once", stale)
	}
	if !d.Wants() {
		t.Fatal("Wants is false with a frame still owed to the new connection")
	}
	select {
	case f := <-app.Frames:
		t.Fatalf("a %dx%d frame of the old shape went to the new connection", f.W, f.H)
	default:
	}

	if !d.Refit(false) {
		t.Fatal("Refit did not see the new canvas")
	}
	if !d.Portrait() {
		t.Fatal("the turned tablet is not portrait")
	}
	if w, h := d.Size(); w != 240 || h != 150 {
		t.Fatalf("after the turn pages are drawn at %dx%d, want 240x150", w, h)
	}
	if err := d.Present(); err != nil {
		t.Fatal(err)
	}
	if f := app.Next(t); f.W != 240 || f.H != 384 {
		t.Fatalf("the frame after the turn is %dx%d, want the whole 240x384", f.W, f.H)
	}

	// And back, with the display dialing as it does when told of the drop.
	app.Turn(384, 240)
	panelscreen.Drop(panelscreen.Current())
	if !d.Refit(true) {
		t.Fatal("Refit(dial) did not connect and see the canvas turned back")
	}
	if w, h := d.Size(); w != 384 || h != 240 || d.Portrait() {
		t.Fatalf("turned back: %dx%d, portrait %v", w, h, d.Portrait())
	}
}
