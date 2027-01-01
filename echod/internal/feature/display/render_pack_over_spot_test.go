//go:build spot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// spotOverHost is useTurnHost with the look asking to be laid over the face, chosen and decoded.
func spotOverHost(t *testing.T, over string, at *addonapi.TurnAt) *turnPackView {
	t.Helper()
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Pack.Over, h.frames.Pack.At = over, at
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	return addonTurnPack("addon:glow")
}

// spotRingPNG is a soft ring of light in c with nothing round it or in it, as a look's frame is drawn.
func spotRingPNG(t *testing.T, c color.RGBA) []byte {
	t.Helper()
	const n = 240
	img := image.NewNRGBA(image.Rect(0, 0, n, n))
	for y := range n {
		for x := range n {
			d := math.Hypot(float64(x)+0.5-n/2, float64(y)+0.5-n/2) / (n / 2)
			v := math.Min(1, 0.9*(math.Exp(-math.Pow((d-0.62)/0.04, 2))+0.3*math.Exp(-math.Pow((d-0.62)/0.14, 2))))
			img.SetNRGBA(x, y, color.NRGBA{c.R, c.G, c.B, uint8(255 * v)})
		}
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func spotPackPixels(img *image.RGBA, in image.Rectangle) (n int) {
	for y := in.Min.Y; y < in.Max.Y; y++ {
		for x := in.Min.X; x < in.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R > 200 && c.G < 60 && c.B < 60 || c.G > 200 && c.R < 60 && c.B < 60 {
				n++
			}
		}
	}
	return n
}

// On the Spot a look laid over the cues is on the face that is up while the cue is, above the
// captions, and gone with the turn; one over Rainbow, which the Spot does not have, is drawn on the
// turn's own face. With SPOT_PREVIEW set, each is written there to look at.
func TestSpotAddonTurnOver(t *testing.T) {
	previewFont(t)
	whole := image.Rect(0, 0, side, side)
	at := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	save := func(name string, img *image.RGBA) {
		dir := os.Getenv("SPOT_PREVIEW")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name+".png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		name, over string
		captions   bool
	}{
		{"turn-addon-over-captions-replying-spot", addonapi.TurnOverCaptions, true},
		{"turn-addon-over-cue-replying-spot", addonapi.TurnOverCue, false},
		{"turn-addon-over-page-replying-spot", addonapi.TurnOverPage, false},
	} {
		spotOverHost(t, c.over, nil)
		if !cueOn() || captionsOn() != c.captions {
			t.Fatalf("over %s: cue %v captions %v", c.over, cueOn(), captionsOn())
		}
		cue, _, heard, reply := cueTurn("replying", "What's the weather tomorrow?", "Tomorrow will be sunny.", captionsOn())
		img := image.NewRGBA(whole)
		r := newRoundRenderer(img)
		s := roundScene{now: at, phase: "idle", cue: cue, heard: heard, reply: reply}
		r.draw(s)
		all := spotPackPixels(img, whole)
		if all == 0 {
			t.Fatalf("over %s: the pictures are not on the face", c.over)
		}
		if c.captions {
			if in := spotPackPixels(img, image.Rect(0, 0, side, captionTop-30)); in != all {
				t.Errorf("over %s: %d of the pictures' pixels are under the captions", c.over, all-in)
			}
		}
		if _, ok := r.packOverEvery(s); !ok {
			t.Errorf("over %s: the face is not drawn again as the pictures play", c.over)
		}
		r.draw(roundScene{now: at.Add(time.Second), phase: "idle"})
		if n := spotPackPixels(img, whole); n != 0 {
			t.Errorf("over %s: %d pixels of the pictures are left after the turn", c.over, n)
		}
		if _, ok := r.packOverEvery(roundScene{now: at, phase: "idle"}); ok {
			t.Errorf("over %s: the face is drawn again for the pictures with no turn on it", c.over)
		}
	}

	// The previews: a look of soft rings, as an add-on would draw one, over the clock's face.
	for _, c := range []struct{ name, over string }{
		{"turn-addon-over-captions-replying-spot", addonapi.TurnOverCaptions},
		{"turn-addon-over-cue-replying-spot", addonapi.TurnOverCue},
	} {
		h := useTurnHost(t, addonapi.TurnAbove)
		h.has = true
		h.frames.Pack.Over = c.over
		red := h.frames.Frames["red"]
		red.Data = spotRingPNG(t, color.RGBA{105, 240, 174, 255})
		h.frames.Frames["red"] = red
		h.frames.Pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{Frames: []string{"red"}, FPS: 1}
		setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
		decodeTurnPack("glow")
		waitPack(t, "addon:glow", true)
		cue, _, heard, reply := cueTurn("replying", "What's the weather tomorrow?", "Tomorrow will be sunny.", captionsOn())
		img := image.NewRGBA(whole)
		newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", cue: cue, heard: heard, reply: reply})
		save(c.name, img)
	}

	// A place of the look's own.
	spotOverHost(t, addonapi.TurnOverCue, &addonapi.TurnAt{X: 0.5, Y: 0.3, Size: 0.25})
	img := image.NewRGBA(whole)
	newRoundRenderer(img).draw(roundScene{now: at, phase: "idle", cue: "listening"})
	want := image.Rect(side/2-side/8, side*3/10-side/8, side/2+side/8, side*3/10+side/8)
	if all, in := spotPackPixels(img, whole), spotPackPixels(img, want); all == 0 || in != all {
		t.Errorf("%d of %d of the pictures' pixels are where the look put them", in, all)
	}

	// No Rainbow on the Spot: the turn's own face.
	spotOverHost(t, addonapi.TurnOverRainbow, nil)
	if cueOn() || !equalizerOn() {
		t.Errorf("over Rainbow on the Spot: cue %v, a face of its own %v", cueOn(), equalizerOn())
	}
}

func spotColorPixels(img *image.RGBA, in image.Rectangle) (red, green int) {
	for y := in.Min.Y; y < in.Max.Y; y++ {
		for x := in.Min.X; x < in.Max.X; x++ {
			c := img.RGBAAt(x, y)
			switch {
			case c.R > 200 && c.G < 60 && c.B < 60:
				red++
			case c.G > 200 && c.R < 60 && c.B < 60:
				green++
			}
		}
	}
	return red, green
}

// Going through Display.turnScene and Display.turnEq as frame() does on the Spot, a look laid over
// Cue, Captions or Page advances through its frames instead of sticking on frame 0, starts each new
// phase from frame 0, settles a Once done look over Captions, and resets when the turn ends or a new
// turn begins. An own-face fallback (TurnOverRainbow on Spot) also advances and resets on idle.
func TestSpotAddonTurnOverAdvancesFrames(t *testing.T) {
	previewFont(t)
	whole := image.Rect(0, 0, side, side)
	t0 := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	for _, over := range []string{addonapi.TurnOverCue, addonapi.TurnOverCaptions, addonapi.TurnOverPage} {
		t.Run(over, func(t *testing.T) {
			v := spotOverHost(t, over, nil)
			v.pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
			v.pack.Phases[addonapi.TurnThinking] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
			v.pack.Phases[addonapi.TurnDone] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}

			img := image.NewRGBA(whole)
			r := newRoundRenderer(img)
			d := &Display{poke: make(chan struct{}, 1)}
			step := func(phase, heard, reply string, at time.Time) (roundScene, int, int) {
				cue, outPhase, h, rep, turnOver := d.turnScene(phase, heard, reply, "")
				eq := d.turnEq(outPhase, cue, turnOver, at)
				s := roundScene{now: at, phase: outPhase, cue: cue, heard: h, reply: rep, turnOver: turnOver, eq: eq}
				r.draw(s)
				red, green := spotColorPixels(img, whole)
				return s, red, green
			}

			if _, red, green := step("listening", "", "", t0); red == 0 || green != 0 {
				t.Fatalf("listening frame 0: red=%d green=%d, want red only", red, green)
			}
			if _, red, green := step("listening", "", "", t0.Add(600*time.Millisecond)); green == 0 || red != 0 {
				t.Fatalf("listening frame 1: red=%d green=%d, want green only", red, green)
			}

			if _, red, green := step("thinking", "lights on", "", t0.Add(1200*time.Millisecond)); red == 0 || green != 0 {
				t.Fatalf("thinking frame 0: red=%d green=%d, want red only", red, green)
			}
			if _, red, green := step("thinking", "lights on", "", t0.Add(1800*time.Millisecond)); green == 0 || red != 0 {
				t.Fatalf("thinking frame 1: red=%d green=%d, want green only", red, green)
			}

			if over == addonapi.TurnOverCaptions {
				if _, red, green := step("lingering", "lights on", "Turned on.", t0.Add(2400*time.Millisecond)); red == 0 || green != 0 {
					t.Fatalf("done frame 0: red=%d green=%d, want red only", red, green)
				}
				s, red, green := step("lingering", "lights on", "Turned on.", t0.Add(3000*time.Millisecond))
				if green == 0 || red != 0 {
					t.Fatalf("done frame 1: red=%d green=%d, want green only", red, green)
				}
				if _, ok := r.packOverEvery(s); ok {
					t.Error("Once done animation did not settle after its last frame")
				}
			}

			// An idle frame resets the phase timer so the next turn starts from frame 0.
			step("idle", "", "", t0.Add(4*time.Second))
			if _, red, green := step("listening", "", "", t0.Add(10*time.Second)); red == 0 || green != 0 {
				t.Fatalf("after idle reset, listening frame 0: red=%d green=%d, want red only", red, green)
			}
			if _, red, green := step("listening", "", "", t0.Add(10600*time.Millisecond)); green == 0 || red != 0 {
				t.Fatalf("after idle reset, listening frame 1: red=%d green=%d, want green only", red, green)
			}

			// A new turn starting without an idle frame also resets via Display.changed.
			d.view = voice.State{Phase: "lingering"}
			d.changed(voice.State{Phase: "listening"})
			if _, red, green := step("listening", "", "", t0.Add(20*time.Second)); red == 0 || green != 0 {
				t.Fatalf("after changed(listening), frame 0: red=%d green=%d, want red only", red, green)
			}
		})
	}

	// Own-face fallback (TurnOverRainbow on Spot): advances on its own face and resets on idle.
	t.Run("own_face", func(t *testing.T) {
		v := spotOverHost(t, addonapi.TurnOverRainbow, nil)
		v.pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
		img := image.NewRGBA(whole)
		r := newRoundRenderer(img)
		d := &Display{poke: make(chan struct{}, 1)}
		step := func(phase string, at time.Time) (int, int) {
			cue, outPhase, h, rep, turnOver := d.turnScene(phase, "", "", "")
			eq := d.turnEq(outPhase, cue, turnOver, at)
			r.draw(roundScene{now: at, phase: outPhase, cue: cue, heard: h, reply: rep, turnOver: turnOver, eq: eq})
			return spotColorPixels(img, whole)
		}
		if red, green := step("listening", t0); red == 0 || green != 0 {
			t.Fatalf("own face frame 0: red=%d green=%d, want red only", red, green)
		}
		if red, green := step("listening", t0.Add(600*time.Millisecond)); green == 0 || red != 0 {
			t.Fatalf("own face frame 1: red=%d green=%d, want green only", red, green)
		}
		step("idle", t0.Add(2*time.Second))
		if red, green := step("listening", t0.Add(10*time.Second)); red == 0 || green != 0 {
			t.Fatalf("own face after idle reset frame 0: red=%d green=%d, want red only", red, green)
		}
	})
}
