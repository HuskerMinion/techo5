//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/xfade"
)

// fadePhoto is a made-up picture: a slope of c with a pattern, so that a scaling or a place that is off shows.
func fadePhoto(w, h int, c color.RGBA) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			k := uint32(128 + 127*x/w)
			if (x/16+y/16)%2 == 0 {
				k = k * 3 / 4
			}
			img.SetRGBA(x, y, color.RGBA{uint8(uint32(c.R) * k / 255), uint8(uint32(c.G) * k / 255), uint8(uint32(c.B) * k / 255), 255})
		}
	}
	return img
}

var (
	redPhoto   = fadePhoto(640, 400, color.RGBA{230, 40, 40, 255})
	greenPhoto = fadePhoto(640, 400, color.RGBA{40, 230, 40, 255})
	bluePhoto  = fadePhoto(640, 400, color.RGBA{40, 40, 230, 255})
	tallPhoto  = fadePhoto(300, 480, color.RGBA{40, 230, 200, 255})
)

// fadePages are the pages a picture may fade on, each made anew with img, as a page is each time
// something on it changes.
var fadePages = map[string]func(img image.Image) dashboard.Drawn{
	"a card": func(img image.Image) dashboard.Drawn {
		return fadePageOf(dashboard.Block{Heading: "Home"}, dashboard.Block{Picture: &dashboard.Picture{Image: img, Name: "Garden", Fade: 7}},
			dashboard.Block{Text: []string{"Under it"}})
	},
	"a gallery": func(img image.Image) dashboard.Drawn {
		return fadePageOf(dashboard.Block{Columns: 2, Pictures: []dashboard.Picture{{Image: bluePhoto, Fade: 8}, {Image: img, Name: "Garden", Fade: 7}}})
	},
	"a picture with elements": func(img image.Image) dashboard.Drawn {
		return fadePageOf(dashboard.Block{Heading: "Home"}, dashboard.Block{Picture: &dashboard.Picture{Image: img, Fade: 7,
			Elements: []dashboard.Element{{X: 0.5, Y: 0.5, ShiftX: -0.5, ShiftY: -0.5, Label: "21.5 °C"}, {X: 0, Y: 0.9, ShiftX: -0.5, ShiftY: -0.5, Icon: "lightbulb", On: true}}}})
	},
	"the whole page": func(img image.Image) dashboard.Drawn {
		return fadePageOf(dashboard.Block{Picture: &dashboard.Picture{Image: img, Name: "Garden", Fade: 7}})
	},
}

func fadePageOf(b ...dashboard.Block) dashboard.Drawn {
	return dashboard.Drawn{Sections: []dashboard.Section{{Blocks: b}}}
}

var fadeStart = time.Unix(1790000000, 0)

// fadeRig is a screen a page is drawn on frame by frame, and at is how far the time has got.
type fadeRig struct {
	*renderer
	t  *testing.T
	at time.Duration
	s  scene
}

func newFadeRig(t *testing.T, page dashboard.Drawn) *fadeRig {
	g := &fadeRig{renderer: newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))), t: t}
	g.show(0, page)
	return g
}

// show draws page whole, after more time.
func (g *fadeRig) show(after time.Duration, page dashboard.Drawn) {
	g.at += after
	g.s = pictureScene(fadeStart.Add(g.at), page, fxNone)
	g.draw(g.s)
}

// again draws the pictures alone, after more time.
func (g *fadeRig) again(after time.Duration) {
	g.t.Helper()
	g.at += after
	g.s.now = fadeStart.Add(g.at)
	if !g.picturesAgain(g.s.now, func() { g.dashHandle(g.s) }) {
		g.t.Fatal("the fade did not move on by itself")
	}
}

func (g *fadeRig) pix() []byte { return bytes.Clone(g.dst.Pix) }

// still fails unless the screen is page as a screen that never faded draws it, and nothing moves.
func (g *fadeRig) still(what string, page dashboard.Drawn) {
	g.t.Helper()
	img := image.NewRGBA(g.dst.Rect)
	newRenderer(img).draw(pictureScene(fadeStart.Add(g.at), page, fxNone))
	if !bytes.Equal(img.Pix, g.dst.Pix) {
		g.t.Errorf("%s: not the page as it is", what)
	}
	if wait, ok := g.picSky.next(0); ok || g.picSky.fading() || g.picSky.moving {
		g.t.Errorf("%s: another frame is wanted in %v", what, wait)
	}
	if g.picturesAgain(fadeStart.Add(g.at+xfade.Frame), func() {}) {
		g.t.Errorf("%s: a frame of its own is drawn", what)
	}
	for _, f := range g.picSky.fades {
		if f.from != nil || f.to != nil {
			g.t.Errorf("%s: a fade's pictures are kept", what)
		}
	}
}

// A picture that changed fades in over the last: it begins at the old one, is half of each half way, each
// frame of its own is to the pixel the whole page drawn then, and it ends at the page as it is, for good.
// To a picture of another shape too, on every page.
func TestAChangedPictureFadesIn(t *testing.T) {
	for name, page := range fadePages {
		for shape, next := range map[string]image.Image{"same": greenPhoto, "another": tallPhoto} {
			t.Run(name+"/"+shape, func(t *testing.T) {
				g := newFadeRig(t, page(redPhoto))
				g.still("the first picture", page(redPhoto))
				before := g.pix()
				g.show(time.Second, page(next))
				if shape == "same" && !bytes.Equal(before, g.dst.Pix) {
					t.Error("the fade does not begin at the old picture")
				}
				if wait, ok := g.picSky.next(10 * time.Millisecond); !ok || wait != xfade.Frame-10*time.Millisecond {
					t.Errorf("the next frame in %v, %v", wait, ok)
				}
				start := g.pix()
				whole := newFadeRig(t, page(redPhoto))
				whole.show(time.Second, page(next))
				g.again(xfade.Frame)
				g.again(xfade.Time/2 - xfade.Frame)
				mid := g.pix()
				whole.show(xfade.Time/2, page(next))
				if !bytes.Equal(mid, whole.dst.Pix) {
					t.Error("half way, a frame of the picture alone is not the page drawn whole")
				}
				g.again(xfade.Time/2 - time.Millisecond)
				if !g.picSky.fading() {
					t.Error("over too soon")
				}
				g.again(time.Millisecond)
				g.still("the end", page(next))
				// Half way each pixel of the picture is half of each: where nothing is drawn over it.
				end := g.pix()
				if name == "the whole page" && shape == "same" {
					for y := 60; y < 300; y += 7 {
						for x := 200; x < 700; x += 7 {
							i := g.dst.PixOffset(x, y)
							for c := range 4 {
								if want := byte((int(start[i+c]) + int(end[i+c])) >> 1); mid[i+c] != want {
									t.Fatalf("half way at %d,%d: %d, want %d", x, y, mid[i+c], want)
								}
							}
						}
					}
				}
				if bytes.Equal(mid, start) || bytes.Equal(mid, end) {
					t.Error("half way it is one of the two")
				}
			})
		}
	}
}

// What is not a changed picture on a card that asked does not fade, and wants no frame.
func TestWhatDoesNotFade(t *testing.T) {
	page := fadePages["a card"]
	plain := func(img image.Image) dashboard.Drawn { // no option, and what a camera's card comes to
		v := page(img)
		v.Sections[0].Blocks[1].Picture.Fade = 0
		return v
	}
	of := func(card uint64, img image.Image) dashboard.Drawn {
		v := page(img)
		v.Sections[0].Blocks[1].Picture.Fade = card
		return v
	}
	loading, failed, large := page(nil), page(nil), page(nil)
	failed.Sections[0].Blocks[1].Picture.Failed = true
	large.Sections[0].Blocks[1].Picture.TooLarge = true
	again := image.NewRGBA(redPhoto.Rect)
	copy(again.Pix, redPhoto.Pix)
	away := fadePageOf(dashboard.Block{Heading: "Elsewhere"})
	for name, pages := range map[string][]dashboard.Drawn{
		"without the option":     {plain(redPhoto), plain(greenPhoto)},
		"the same picture again": {page(redPhoto), page(redPhoto), page(again)},
		"the first picture":      {loading, page(greenPhoto)},
		"after a failed one":     {page(redPhoto), failed, page(greenPhoto)},
		"a failed one":           {page(redPhoto), failed},
		"one too large":          {page(redPhoto), large},
		"after one too large":    {page(redPhoto), large, page(greenPhoto)},
		"another page":           {of(1, redPhoto), of(2, greenPhoto)},
		"back from another page": {page(redPhoto), away, page(greenPhoto)},
	} {
		g := newFadeRig(t, pages[0])
		for _, p := range pages[1:] {
			g.show(time.Second, p)
		}
		g.still(name, pages[len(pages)-1])
	}
	// Changed while the screen was dark or the page was not drawn.
	g := newFadeRig(t, page(redPhoto))
	g.show(fadeForget+time.Second, page(greenPhoto))
	g.still("after a while", page(greenPhoto))
	(&Display{r: g.renderer}).picturesForget()
	g.show(time.Second, page(redPhoto))
	g.still("after the dark", page(redPhoto))
	g.show(time.Second, page(greenPhoto))
	if !g.picSky.fading() {
		t.Error("no fade after all that")
	}
	g.show(-time.Hour, page(greenPhoto))
	g.still("a clock set back", page(greenPhoto))
}

// A picture that comes mid-fade fades in from what is on the screen, with no jump, and one that is only
// the same fetched again leaves the fade as it was.
func TestAPictureMidFade(t *testing.T) {
	for name, page := range fadePages {
		g := newFadeRig(t, page(redPhoto))
		g.show(time.Second, page(greenPhoto))
		g.again(xfade.Time / 2)
		mid := g.pix()
		again := image.NewRGBA(greenPhoto.Rect)
		copy(again.Pix, greenPhoto.Pix)
		g.show(0, page(again))
		if !bytes.Equal(mid, g.dst.Pix) {
			t.Errorf("%s: the same picture again moved the fade", name)
		}
		g.again(xfade.Time / 4)
		mid = g.pix()
		g.show(0, page(bluePhoto))
		if !bytes.Equal(mid, g.dst.Pix) {
			t.Errorf("%s: a jump as the third picture came", name)
		}
		g.again(xfade.Time - time.Millisecond)
		if !g.picSky.fading() {
			t.Errorf("%s: the third picture's fade is cut short", name)
		}
		g.again(time.Millisecond)
		g.still(name, page(bluePhoto))
	}
}

// With the weather over it a picture fades under the weather, which keeps its own pace, and goes on once
// the fade is over.
func TestAFadeUnderTheWeather(t *testing.T) {
	page := func(img image.Image) dashboard.Drawn {
		v := fadePages["a picture with elements"](img)
		v.Sections[0].Blocks[1].Picture.Weather = true
		return v
	}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(pictureScene(fadeStart, page(redPhoto), fxRain))
	r.draw(pictureScene(fadeStart.Add(artFxFrame), page(greenPhoto), fxRain))
	at := r.picSky.at
	now := fadeStart.Add(artFxFrame + xfade.Frame)
	if !r.picturesAgain(now, func() {}) || !r.picSky.at.Equal(at) || !r.picSky.fading() {
		t.Error("the weather went at the fade's pace")
	}
	if !r.picturesAgain(now.Add(artFxFrame), func() {}) || r.picSky.at.Equal(at) {
		t.Error("the weather stands still in a fade")
	}
	if !r.picturesAgain(now.Add(xfade.Time), func() {}) || r.picSky.fading() || !r.picSky.moving {
		t.Error("the weather stops with the fade")
	}
	if wait, ok := r.picSky.next(0); !ok || wait != artFxFrame {
		t.Errorf("then the next frame in %v, %v", wait, ok)
	}
	if !r.picturesAgain(now.Add(2*time.Second), func() {}) {
		t.Error("the weather does not go on")
	}
}

// With something over the picture no frame draws it alone, and the page's own come seldom; the fade still
// ends when it would have.
func TestAFadeUnderWhatIsOverIt(t *testing.T) {
	page := fadePages["the whole page"]
	g := newFadeRig(t, page(redPhoto))
	s := pictureScene(fadeStart.Add(time.Second), page(greenPhoto), fxNone)
	s.showVolume, s.volume = true, 5
	g.draw(s)
	if g.picturesAgain(s.now.Add(xfade.Frame), func() {}) {
		t.Error("a frame of the picture alone wiped the volume away")
	}
	if wait, ok := g.picSky.next(0); !ok || wait != artFxFrame {
		t.Errorf("the next frame in %v, %v", wait, ok)
	}
	s.now = s.now.Add(xfade.Time)
	g.draw(s)
	if _, ok := g.picSky.next(0); ok {
		t.Error("the fade goes on under it")
	}
}

// BenchmarkPictureFade is a frame of a fade, the card's picture alone, beside the whole page drawn with
// the fade on it and with none.
func BenchmarkPictureFade(b *testing.B) {
	for _, name := range []string{"a card", "the whole page"} {
		page := fadePages[name]
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.draw(pictureScene(fadeStart, page(redPhoto), fxNone))
		s := pictureScene(fadeStart.Add(time.Second), page(greenPhoto), fxNone)
		r.draw(s)
		s.now = s.now.Add(xfade.Time / 2)
		b.Run(name+"/fade frame", func(b *testing.B) {
			for b.Loop() {
				if !r.picturesAgain(s.now, func() { r.dashHandle(s) }) {
					b.Fatal("no fade")
				}
			}
		})
		b.Run(name+"/whole page fading", func(b *testing.B) {
			for b.Loop() {
				r.draw(s)
			}
		})
		b.Run(name+"/whole page", func(b *testing.B) {
			q := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
			for b.Loop() {
				q.draw(s)
			}
		})
	}
}

// A fade is one line in the log once it is over, saying what of the screen it drew, and one a minute at
// most; nothing is written while nothing fades, or for one its page went away from.
func TestAFadeIsLoggedOnce(t *testing.T) {
	var logs bytes.Buffer
	was := slog.Default()
	defer slog.SetDefault(was)
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	page := fadePages["a card"]
	g := newFadeRig(t, page(redPhoto))
	var tally fadeTally
	count := func(dash, alone bool) {
		tally.frame(&g.picSky, dash, alone, time.Now(), 0, func() bool { return true })
	}
	run := func(img image.Image) {
		g.show(time.Second, page(img))
		count(true, false)
		g.again(xfade.Time / 2)
		count(true, true)
		g.again(xfade.Time / 2)
		count(true, true)
	}
	count(true, false)
	if logs.Len() != 0 || tally.frames != 0 {
		t.Errorf("with no fade: %s", &logs)
	}
	run(greenPhoto)
	line := logs.String()
	if strings.Count(line, "\n") != 1 {
		t.Fatalf("one fade: %s", line)
	}
	for _, want := range []string{"level=INFO", `msg="picture fade"`, "frames=3", "whole_page=1", "took_ms=", "mean_ms=", "worst_ms=", "area=card", "cards=1", "drawn_by=gpu", "not_logged=0"} {
		if !strings.Contains(line, want) {
			t.Errorf("no %s in %s", want, line)
		}
	}
	logs.Reset()
	run(redPhoto)
	if logs.Len() != 0 {
		t.Errorf("a second within the minute: %s", &logs)
	}
	tally.said = tally.said.Add(-fadeSaid)
	run(greenPhoto)
	if !strings.Contains(logs.String(), "not_logged=1") {
		t.Errorf("a minute later: %s", &logs)
	}
	logs.Reset()
	tally.said = time.Time{}
	g.show(time.Second, page(bluePhoto))
	count(true, false)
	g.s.showDash = false
	g.draw(g.s)
	count(false, false)
	count(true, false)
	if logs.Len() != 0 || tally.on {
		t.Errorf("the page gone mid-fade: %s", &logs)
	}
}
