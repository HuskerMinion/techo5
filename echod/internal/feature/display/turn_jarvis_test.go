//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
)

// jarvisTurnAt is a whole turn played out at t seconds in: listening to a voice coming and going,
// thinking, answering, then the answer lingering on with the voice gone.
func jarvisTurnAt(start time.Time, t float64) scene {
	heard, reply := "What's the weather tomorrow?", "Tomorrow will be sunny, with a high of 74 and a low of 51."
	voice := func(seed int) *eqView {
		amp := 0.25 + 0.7*math.Abs(math.Sin(t*5.3)*math.Sin(t*1.7+0.4))
		l, p := eqVoice(amp, seed)
		return &eqView{level: l, peak: p}
	}
	now := start.Add(time.Duration(t * float64(time.Second)))
	var s scene
	switch {
	case t < 3.5:
		s = scene{now: now, phase: "listening", eq: voice(1)}
	case t < 6.5:
		s = scene{now: now, phase: "thinking", heard: heard, eq: eqFor("thinking", false, now)}
	case t < 10.5:
		s = scene{now: now, phase: "replying", heard: heard, reply: reply, eq: voice(7)}
	default:
		quiet := make([]float64, eqBands)
		s = scene{now: now, phase: "lingering", heard: heard, reply: reply, eq: &eqView{level: quiet, peak: quiet, quiet: true}}
	}
	s.eq.style, s.eq.phase = "jarvis", s.phase
	return s
}

// A turn drawn frame by frame eases from one look into the next and comes to rest once it is over;
// JARVIS_PREVIEW names a folder to write the frames to, ten a second as the device draws them, to look
// at without a device.
func TestJarvisTurnPlays(t *testing.T) {
	dir := os.Getenv("JARVIS_PREVIEW")
	jarvisState.set = false
	start := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	var last scene
	for i := range 125 {
		last = jarvisTurnAt(start, float64(i)/10)
		r.draw(last)
		if dir == "" {
			continue
		}
		f, err := os.Create(filepath.Join(dir, fmt.Sprintf("jarvis-%03d.png", i)))
		if err != nil {
			t.Fatal(err)
		}
		if err := png.Encode(f, r.dst); err != nil {
			t.Fatal(err)
		}
		f.Close()
	}
	if !jarvisSettled(last.eq, false) {
		t.Errorf("two seconds into lingering the ring is still moving: %+v, ripple %.3f", jarvisState.look, jarvisState.flash)
	}
	if jarvisSettled(&eqView{style: "jarvis", phase: "thinking"}, false) {
		t.Error("a ring at rest after its answer counts as settled for thinking")
	}
	if !jarvisSettled(&eqView{style: "orb", phase: "thinking"}, false) {
		t.Error("another turn screen waits on the ring to settle")
	}
}

// brightest is the most of channel ch (0 red, 1 green, 2 blue) in area.
func brightest(img *image.RGBA, area image.Rectangle, ch int) uint8 {
	m := uint8(0)
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			m = max(m, img.Pix[img.PixOffset(x, y)+ch])
		}
	}
	return m
}

// The ring is cyan, amber once a request has failed, and red at night, on every panel.
func TestJarvisColors(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	quiet := func(night bool) *eqView {
		return &eqView{level: make([]float64, eqBands), peak: make([]float64, eqBands), quiet: true, night: night,
			style: "jarvis", phase: "lingering"}
	}
	for _, panel := range showPanels() {
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		r := newRenderer(img)
		page := func(s scene) image.Rectangle {
			jarvisState.set = false
			r.draw(s)
			return img.Rect
		}
		all := page(scene{now: at, phase: "lingering", heard: "Turn on the porch light", reply: "The porch light is on.", eq: quiet(false)})
		if b, rd := brightest(img, all, 2), brightest(img, all, 0); b < 200 || rd > b {
			t.Errorf("%s: an answered turn's ring has blue %d and red %d, want cyan", panel.name, b, rd)
		}
		all = page(scene{now: at, phase: "lingering", heard: "Turn on the porch light", failed: voice.FailedTimeout, eq: quiet(false)})
		if rd, b := brightest(img, all, 0), brightest(img, all, 2); rd < 200 || b > rd {
			t.Errorf("%s: a failed turn's ring has red %d and blue %d, want amber", panel.name, rd, b)
		}
		all = page(scene{now: at, phase: "lingering", heard: "Turn on the porch light", reply: "The porch light is on.", eq: quiet(true)})
		if rd, b := brightest(img, all, 0), brightest(img, all, 2); rd < 120 || b > rd {
			t.Errorf("%s: at night the ring has red %d and blue %d, want red", panel.name, rd, b)
		}
	}
}

// The Jarvis page has no words: a turn with what was heard and the answer is drawn just as one
// without them, in every phase, on every panel.
func TestJarvisShowsNoWords(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	l, p := eqVoice(0.6, 2)
	for _, panel := range showPanels() {
		for _, phase := range []string{"listening", "thinking", "replying", "lingering"} {
			frame := func(heard, reply string) []byte {
				img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
				jarvisState.set = false
				newRenderer(img).draw(scene{now: at, phase: phase, heard: heard, reply: reply,
					eq: &eqView{level: l, peak: p, style: "jarvis", phase: phase}})
				return img.Pix
			}
			if string(frame("Turn on the porch light", "The porch light is on.")) != string(frame("", "")) {
				t.Errorf("%s %s: the words are on the page", panel.name, phase)
			}
		}
	}
}

// A finished turn in the Jarvis style is over once the ring has had time to come to rest; one that
// failed stays for its line to be read, and the other turn screens keep their answer up.
func TestJarvisGoesBackToThePage(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Screen().TurnStyle("jarvis"); err != nil {
		t.Fatal(err)
	}
	if jarvisOver("", jarvisAfter/2) {
		t.Error("over before the ring has come to rest")
	}
	if !jarvisOver("", jarvisAfter) {
		t.Error("still up after the ring has come to rest")
	}
	if jarvisOver(voice.FailedTimeout, 10*jarvisAfter) {
		t.Error("a failed request's line is put away with the ring")
	}
	if err := config.Set().Screen().TurnStyle("orb"); err != nil {
		t.Fatal(err)
	}
	if jarvisOver("", 10*jarvisAfter) {
		t.Error("another turn screen's answer is put away")
	}
}

// The inner ring swells with the voice being heard: more of the middle is lit for a loud voice than
// for a quiet one.
func TestJarvisListensToTheVoice(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	lit := func(amp float64) int {
		l, p := eqVoice(amp, 3)
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		fillCanvas(img, eqGround)
		jarvisState.set = false
		band := image.Rect(40, 60, show8Wide-40, 524)
		drawJarvis(img, band, &eqView{level: l, peak: p, style: "jarvis", phase: "listening"}, false, at, eqGround)
		cx, cy, R := band.Dx()/2+band.Min.X, band.Dy()/2+band.Min.Y, int(float64(keptBand(band).Dy())*jarvisBandOf)
		n := 0
		for y := cy - R/2; y < cy+R/2; y++ {
			for x := cx - R/2; x < cx+R/2; x++ {
				if c := img.RGBAAt(x, y); luma(c.R, c.G, c.B) > 90 {
					n++
				}
			}
		}
		return n
	}
	if quiet, loud := lit(0.05), lit(0.95); loud <= quiet {
		t.Errorf("a loud voice lights %d pixels of the middle, a quiet one %d", loud, quiet)
	}
}

// On a light skin's ground the ring is drawn in dark ink, with nothing lighter than the ground.
func TestJarvisOnALightGround(t *testing.T) {
	at := time.Date(2026, 12, 10, 20, 0, 0, 0, time.Local)
	ground := color.RGBA{242, 242, 242, 255}
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, 480))
	fillCanvas(img, ground)
	jarvisState.set = false
	l, p := eqVoice(0.6, 1)
	drawJarvis(img, img.Rect, &eqView{level: l, peak: p, style: "jarvis", phase: "replying"}, false, at, ground)
	dark := 0
	for y := range img.Rect.Dy() {
		for x := range img.Rect.Dx() {
			c := img.RGBAAt(x, y)
			if c.R > ground.R || c.G > ground.G || c.B > ground.B {
				t.Fatalf("(%d, %d) is %v, lighter than the ground", x, y, c)
			}
			if luma(c.R, c.G, c.B) < 100 {
				dark++
			}
		}
	}
	if dark == 0 {
		t.Error("no dark ink on the light ground")
	}
}
