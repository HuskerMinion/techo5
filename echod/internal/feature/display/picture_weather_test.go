//go:build !dot && !spot

package display

import (
	"bytes"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// rainyPage is the page of buttons as a card in a column under a heading, asking for the weather.
func rainyPage(lone bool) dashboard.Drawn {
	page, _ := buttonsPage()
	page.Sections[0].Blocks[0].Picture.Weather = true
	if !lone {
		page.Sections[0].Blocks = append([]dashboard.Block{{Heading: "Home"}}, page.Sections[0].Blocks...)
	}
	return page
}

func pictureScene(at time.Time, page dashboard.Drawn, fx skyFx) scene {
	return scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page, picFx: fx}
}

// The weather is on the card's picture and nowhere else, only on a card that asks for it, and takes none
// of its taps.
func TestWeatherFallsOnThePictureAlone(t *testing.T) {
	at := time.Unix(1790000000, 0)
	for _, fx := range []skyFx{fxRain, fxPour, fxSnow, fxSleet, fxHail, fxFog, fxWind} {
		dry, wet := image.NewRGBA(image.Rect(0, 0, showWide, showHigh)), image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		a, b := newRenderer(dry), newRenderer(wet)
		page := rainyPage(false)
		a.draw(pictureScene(at, page, fxNone))
		b.draw(pictureScene(at, page, fx))
		was, _ := a.dash()
		tiles, _ := b.dash()
		if len(b.picSky.drawn) != 1 || len(tiles) != len(was) {
			t.Fatalf("sky %d: %d pictures with weather, %d taps where there were %d", fx, len(b.picSky.drawn), len(tiles), len(was))
		}
		clip, in := b.picSky.drawn[0].clip, 0
		for y := range showHigh {
			for x := range showWide {
				if dry.RGBAAt(x, y) == wet.RGBAAt(x, y) {
					continue
				}
				if !image.Pt(x, y).In(clip) {
					t.Fatalf("sky %d: weather at %d,%d, off the picture at %v", fx, x, y, clip)
				}
				in++
			}
		}
		if in == 0 {
			t.Errorf("sky %d: nothing falls", fx)
		}
		page.Sections[0].Blocks[1].Picture.Weather = false
		b.draw(pictureScene(at, page, fx))
		if !bytes.Equal(dry.Pix, wet.Pix) || b.picSky.moving {
			t.Errorf("sky %d: weather on a card that did not ask for it", fx)
		}
	}
}

// A frame that only moves the weather is, to the pixel, the whole page drawn at that time, with the
// handle over a picture that fills the screen.
func TestMovingTheWeatherIsAsDrawingItAll(t *testing.T) {
	at := time.Unix(1790000000, 0)
	for _, lone := range []bool{true, false} {
		moved, whole := image.NewRGBA(image.Rect(0, 0, showWide, showHigh)), image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		a, b := newRenderer(moved), newRenderer(whole)
		s := pictureScene(at, rainyPage(lone), fxRain)
		a.draw(s)
		first := bytes.Clone(moved.Pix)
		for i := 1; i <= 3; i++ {
			s.now = at.Add(time.Duration(i) * artFxFrame)
			if !a.picturesAgain(s.now, func() { a.dashHandle(s) }) {
				t.Fatalf("lone %v: the weather did not move on", lone)
			}
		}
		b.draw(s)
		if !bytes.Equal(moved.Pix, whole.Pix) {
			t.Errorf("lone %v: moved on, the page is not as drawn whole", lone)
		}
		if bytes.Equal(first, moved.Pix) {
			t.Errorf("lone %v: nothing moved", lone)
		}
	}
}

// With something over the picture, or a tile on it pressed, no frame moves the weather alone: it would
// wipe that away. The weather stands still under it, and goes on from there.
func TestTheWeatherWaitsUnderWhatIsOverIt(t *testing.T) {
	at := time.Unix(1790000000, 0)
	img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
	r := newRenderer(img)
	plain := pictureScene(at, rainyPage(true), fxRain)
	for name, over := range map[string]func(*scene){
		"the volume":     func(s *scene) { s.showVolume, s.volume = true, 5 },
		"a pressed tile": func(s *scene) { s.press = pressView{on: true, at: image.Pt(showWide/8, showHigh/6)} },
		"a light's card": func(s *scene) { s.dashColor = &dashboard.LightColor{} },
	} {
		r.draw(plain)
		if !r.picSky.moving {
			t.Fatal("the weather does not move on a plain page")
		}
		s := plain
		over(&s)
		r.draw(s)
		if r.picSky.moving || r.picturesAgain(at.Add(artFxFrame), func() {}) {
			t.Errorf("the weather moves over %s", name)
		}
		stood := r.picSky.at
		s.now = at.Add(time.Minute)
		r.draw(s)
		if !r.picSky.at.Equal(stood) {
			t.Errorf("under %s the weather went on by %v", name, r.picSky.at.Sub(stood))
		}
	}
}

// After a slow frame the weather goes on by a step, not by all the time that passed.
func TestTheWeatherDoesNotJump(t *testing.T) {
	at := time.Unix(1790000000, 0)
	w := picWeather{}
	w.begin(fxRain, at)
	w.moving = true
	w.advance(at.Add(100 * time.Millisecond))
	w.advance(at.Add(5 * time.Second))
	if got := w.at.Sub(at); got != 100*time.Millisecond+picStep {
		t.Errorf("went on by %v", got)
	}
	w.advance(at) // the clock set back
	if got := w.at.Sub(at); got != 100*time.Millisecond+picStep {
		t.Errorf("a clock set back moved it to %v", got)
	}
}

// A storm rains without lightning, and a calm sky leaves the picture alone.
func TestPictureSkies(t *testing.T) {
	for fx, want := range map[skyFx]skyFx{fxStorm: fxPour, fxClear: fxNone, fxClearNight: fxNone, fxCloudy: fxNone, fxNone: fxNone, fxRain: fxRain, fxSnow: fxSnow, fxFog: fxFog, fxWind: fxWind} {
		if got := pictureFx(fx); got != want {
			t.Errorf("sky %d over a picture is %d, want %d", fx, got, want)
		}
	}
}

// A scaled picture is kept only while it is on the page.
func TestScaledPicturesAreLetGo(t *testing.T) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	s := pictureScene(time.Unix(1790000000, 0), rainyPage(false), fxRain)
	r.draw(s)
	kept := r.picSky.scaled[0].img
	r.draw(s)
	if len(r.picSky.scaled) != 1 || r.picSky.scaled[0].img != kept {
		t.Error("the picture was scaled again")
	}
	// One already the size it is drawn at is not copied, wherever its own corner is.
	img := image.NewRGBA(image.Rect(5, 7, 65, 47))
	if r.picSky.of(img, img.Rect.Size()) != img {
		t.Error("a picture of the right size was copied")
	}
	s.showDash = false
	r.draw(s)
	if len(r.picSky.scaled) != 0 || r.picSky.moving {
		t.Error("the picture is kept with the page gone")
	}
}

func BenchmarkPictureRain(b *testing.B) {
	for name, lone := range map[string]bool{"screen": true, "card": false} {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		at := time.Unix(1790000000, 0)
		s := pictureScene(at, rainyPage(lone), fxRain)
		r.draw(s)
		b.Run(name+"/moved", func(b *testing.B) {
			for b.Loop() {
				at = at.Add(artFxFrame)
				r.picturesAgain(at, func() { r.dashHandle(s) })
			}
		})
		b.Run(name+"/whole", func(b *testing.B) {
			for b.Loop() {
				r.draw(s)
			}
		})
	}
}
