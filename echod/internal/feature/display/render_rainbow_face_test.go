//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/rainbow"
	"github.com/HuskerMinion/techo5/echod/internal/lib/spectrum"
)

// rainbowFaceTurn is a turn as the cue sees it, by the second from its start: listening, thinking,
// answering, and the answer lingering after it.
func rainbowFaceTurn(s scene, at float64) scene {
	const heard, reply = "turn on the kitchen lights", "Done, the kitchen lights are on at 80% brightness."
	s.phase = "idle"
	switch {
	case at < 2.5:
		s.cue = "listening"
		if at > 1.4 {
			s.heard = heard
		}
	case at < 4:
		s.cue, s.heard = "thinking", heard
	case at < 6.5:
		s.cue, s.heard, s.reply, s.said = "replying", heard, reply, (at-4)/2.5
	default:
		s.cue, s.heard, s.reply, s.said = "lingering", heard, reply, 1
	}
	return s
}

// rainbowFaceFrames draws a turn in the style given on a w by h screen, a frame each 50 ms as Rainbow
// is paced, and hands each frame to each, with the second it was drawn at.
func rainbowFaceFrames(t *testing.T, style string, w, h int, until float64, each func(at float64, img *image.RGBA)) {
	t.Helper()
	rainbowFaceFramesFrom(t, style, w, h, until, time.Date(2026, time.December, 3, 15, 0, 0, 0, time.Local), false, each)
}

// rainbowFaceFramesFrom is rainbowFaceFrames from start, with a voice heard and an answer spoken into
// the microphone's and the speaker's spectrum as the turn goes if voiced: the face's eyes swell and
// its mouth moves with them. The spectrum listens only near the wall clock, so start is then now.
func rainbowFaceFramesFrom(t *testing.T, style string, w, h int, until float64, start time.Time, voiced bool, each func(at float64, img *image.RGBA)) {
	t.Helper()
	if err := config.Set().Screen().TurnStyle(style); err != nil {
		t.Fatal(err)
	}
	faceState.set = false // the face eases from the frame before: start each turn afresh
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, w, h)))
	for at := 0.0; at <= until; at += 0.05 {
		s := rainbowFaceTurn(scene{now: start.Add(time.Duration(at * float64(time.Second)))}, at)
		if voiced {
			speak(s.cue, at)
		}
		r.draw(s)
		each(at, r.dst)
	}
}

// Rainbow and face is offered where Rainbow is, and is a Rainbow: a cue with captions, the page left
// up.
func TestRainbowFaceIsARainbow(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	offered := false
	for _, o := range turnStyleOptions() {
		offered = offered || o == "Rainbow and face"
	}
	anime := false
	for _, o := range turnStyleOptions() {
		anime = anime || o == "Rainbow and anime face"
	}
	if anime != hasRainbow {
		t.Fatalf("Rainbow and anime face offered %v, Rainbow %v", anime, hasRainbow)
	}
	if offered != hasRainbow {
		t.Fatalf("Rainbow and face offered %v, Rainbow %v", offered, hasRainbow)
	}
	if err := config.Set().Screen().TurnStyle("rainbowface"); err != nil {
		t.Fatal(err)
	}
	if !rainbowOn() || !rainbowFaceOn() || rainbowAnimeOn() || !cueOn() || !captionsOn() || equalizerOn() {
		t.Errorf("rainbowface: rainbow %v face %v anime %v cue %v captions %v equalizer %v", rainbowOn(), rainbowFaceOn(),
			rainbowAnimeOn(), cueOn(), captionsOn(), equalizerOn())
	}
	if err := config.Set().Screen().TurnStyle("rainbowanime"); err != nil {
		t.Fatal(err)
	}
	if !rainbowOn() || !rainbowFaceOn() || !rainbowAnimeOn() || !cueOn() || !captionsOn() {
		t.Errorf("rainbowanime: rainbow %v face %v anime %v cue %v captions %v", rainbowOn(), rainbowFaceOn(),
			rainbowAnimeOn(), cueOn(), captionsOn())
	}
	if err := config.Set().Screen().TurnStyle("rainbow"); err != nil {
		t.Fatal(err)
	}
	if rainbowFaceOn() {
		t.Error("plain Rainbow has the face")
	}
}

// The face is drawn only in the room above the card, and only while Rainbow's light is on: Rainbow
// and face's frames are Rainbow's own everywhere else, and its own again once the light is out. The
// turn's entry is left out of the comparison: its blurred copies of the page are made beside the
// frames, so no two runs of it are the same to the pixel.
func TestRainbowFaceStaysAboveTheCard(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	for _, panel := range showPanels() {
		const until = 9.0
		var plain []*image.RGBA
		rainbowFaceFrames(t, "rainbow", panel.wide, panel.high, until, func(_ float64, img *image.RGBA) {
			plain = append(plain, cloneRGBA(img))
		})
		room := rainbow.RoomAbove(panel.wide, panel.high)
		if room.Dy() < 60 {
			t.Fatalf("%s: room above the card %v, too small for a face", panel.name, room)
		}
		allowed := room
		for _, style := range []string{"rainbowface", "rainbowanime"} {
			i, drawn := 0, 0
			rainbowFaceFrames(t, style, panel.wide, panel.high, until, func(at float64, img *image.RGBA) {
				p := plain[i]
				i++
				if at < 1.5 {
					return
				}
				changed := false
				for y := 0; y < panel.high; y++ {
					for x := 0; x < panel.wide; x++ {
						o := img.PixOffset(x, y)
						if img.Pix[o] == p.Pix[o] && img.Pix[o+1] == p.Pix[o+1] && img.Pix[o+2] == p.Pix[o+2] {
							continue
						}
						changed = true
						if !(image.Point{x, y}).In(allowed) {
							t.Fatalf("%s %s at %.2fs: the face changed (%d,%d), outside the room %v", panel.name, style, at, x, y, allowed)
						}
					}
				}
				if changed {
					drawn++
				}
				if at > 8.9 && changed {
					t.Errorf("%s %s: the face is still up at %.2fs, after the light", panel.name, style, at)
				}
			})
			if drawn < 40 {
				t.Errorf("%s %s: the face was drawn in %d frames of the turn", panel.name, style, drawn)
			}
		}
	}
}

// Rainbow and big face puts the card at the left and the face beside it at the right: the card is
// never over the room the face is drawn in, and the face is drawn through the turn.
func TestBigFaceBesideTheCard(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this device")
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	for _, panel := range showPanels() {
		if err := config.Set().Screen().TurnStyle("rainbowbig"); err != nil {
			t.Fatal(err)
		}
		bigSpring.set = false
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high)))
		room := rainbow.RoomBeside(panel.wide, panel.high)
		if room.Dx() < 100 || room.Dy() < 150 {
			t.Fatalf("%s: room beside the card %v, too small for the face", panel.name, room)
		}
		start := time.Date(2026, time.December, 3, 15, 0, 0, 0, time.Local)
		cards, lit := 0, 0
		for at := 0.0; at <= 9; at += 0.05 {
			r.draw(rainbowFaceTurn(scene{now: start.Add(time.Duration(at * float64(time.Second)))}, at))
			r.zmu.Lock()
			card := r.captionsAt
			r.zmu.Unlock()
			if !card.Empty() {
				cards++
				if card.Overlaps(room) {
					t.Fatalf("%s at %.2fs: the card %v is over the face's room %v", panel.name, at, card, room)
				}
				if card.Min.X > panel.wide/4 {
					t.Fatalf("%s at %.2fs: the card %v is not at the left", panel.name, at, card)
				}
			}
			if r.rainbow.Light() > 0.5 {
				// The face is drawn: the room has pixels of its cool white ink (the clock's ink is warm).
				ink := 0
				for y := room.Min.Y; y < room.Max.Y; y += 3 {
					for x := room.Min.X; x < room.Max.X; x += 3 {
						if c := r.dst.RGBAAt(x, y); c.R > 200 && c.G > 200 && c.B > 200 && c.B >= c.R {
							ink++
						}
					}
				}
				if ink > 40 {
					lit++
				}
			}
		}
		if cards < 40 || lit < 40 {
			t.Errorf("%s: the card was up %d frames, the face lit %d", panel.name, cards, lit)
		}
	}
}

// The big face is sad for a failed request or an answer that is sorry, bright for one with an
// exclamation mark, and plainly friendly otherwise.
func TestBigMood(t *testing.T) {
	for _, c := range []struct{ reply, failed, want string }{
		{"Done, the kitchen lights are on.", "", ""},
		{"", "timeout", "sad"},
		{"Sorry, I couldn't find a device called that.", "", "sad"},
		{"Leider kenne ich dieses Gerät nicht.", "", "sad"},
		{"К сожалению, я не знаю.", "", "sad"},
		{"Happy birthday!", "", "bright"},
	} {
		if got := bigMood(c.reply, c.failed); got != c.want {
			t.Errorf("bigMood(%q, %q) = %q, want %q", c.reply, c.failed, got, c.want)
		}
	}
}

// One frame of the big face, the size it is drawn on a Show 8.
func BenchmarkBigFace(b *testing.B) {
	dst := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	room := rainbow.RoomBeside(show8Wide, show8High)
	side := min(room.Dx(), room.Dy())
	band := image.Rect(room.Min.X, room.Min.Y, room.Min.X+side, room.Min.Y+side)
	at := time.Now()
	for b.Loop() {
		at = at.Add(50 * time.Millisecond)
		drawBigFace(dst, band, eqFor("replying", false, at), at, "", 1)
	}
}

// The shade darkens most in the middle, not at all at its edge, and never brightens.
func TestFaceShade(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 200))
	for i := range img.Pix {
		img.Pix[i] = 240
	}
	band := image.Rect(50, 50, 150, 150)
	faceShade(img, band, 0.5, 0, image.Rectangle{})
	mid := img.RGBAAt(100, 100).R
	if math.Abs(float64(mid)-120) > 3 {
		t.Errorf("the middle is %d, want about half of 240", mid)
	}
	if c := img.RGBAAt(0, 0).R; c != 240 {
		t.Errorf("outside the patch %d, want it untouched", c)
	}
	if c := img.RGBAAt(100, 51).R; c < 230 {
		t.Errorf("at the patch's top edge %d, want it all but untouched", c)
	}
}

// RAINBOW_FACE_SHOTS=dir writes a turn's frames in Rainbow and face, to look at.
func TestRainbowFaceShots(t *testing.T) {
	dir := os.Getenv("RAINBOW_FACE_SHOTS")
	if dir == "" {
		t.Skip("RAINBOW_FACE_SHOTS not set")
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().TurnStyle("") })
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, style := range []string{"rainbowface", "rainbowanime", "rainbowbig"} {
		for _, panel := range showPanels() {
			rainbowFaceFramesFrom(t, style, panel.wide, panel.high, 9, time.Now(), true, func(at float64, img *image.RGBA) {
				n := int(math.Round(at * 20))
				if n%2 != 0 {
					return
				}
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("%s-%s-%03d.png", style, panel.name, n/2)))
				if err != nil {
					t.Fatal(err)
				}
				defer f.Close()
				if err := png.Encode(f, img); err != nil {
					t.Fatal(err)
				}
			})
		}
	}
}

// speak puts a voice into the spectrum the turn's phase reads: syllables of a few tones, loud and soft.
func speak(cue string, at float64) {
	a, rate := spectrum.Mic, 16000.0
	switch cue {
	case "listening":
	case "replying":
		a, rate = spectrum.Speaker, 48000
	default:
		return
	}
	loud := math.Max(0, math.Sin(at*9.3)*0.6+math.Sin(at*3.1+1)*0.5)
	n := int(rate * 0.05)
	out := make([]int16, n)
	for i := range out {
		x := float64(i) / rate
		v := math.Sin(2*math.Pi*220*x) + 0.6*math.Sin(2*math.Pi*660*x) + 0.4*math.Sin(2*math.Pi*1500*x)
		out[i] = int16(9000 * loud * v)
	}
	if cue == "replying" {
		st := make([]byte, 4*n)
		for i, v := range out {
			st[4*i], st[4*i+1], st[4*i+2], st[4*i+3] = byte(v), byte(uint16(v)>>8), byte(v), byte(uint16(v)>>8)
		}
		a.PushStereo(st)
		return
	}
	a.Push(out)
}

func cloneRGBA(img *image.RGBA) *image.RGBA {
	c := image.NewRGBA(img.Rect)
	copy(c.Pix, img.Pix)
	return c
}
