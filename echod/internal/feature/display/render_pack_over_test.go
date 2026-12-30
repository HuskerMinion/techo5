//go:build !dot && !spot

package display

import (
	"image"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// overRainbowHost is overHost for a look over Rainbow.
func overRainbowHost(t *testing.T, place string) *turnPackView {
	t.Helper()
	return overHost(t, place, addonapi.TurnOverRainbow, nil)
}

// overHost is useTurnHost with the look asking to be laid over a page (over), at a place of its own if
// at says, chosen and decoded.
func overHost(t *testing.T, place, over string, at *addonapi.TurnAt) *turnPackView {
	t.Helper()
	h := useTurnHost(t, place)
	h.has = true
	h.frames.Pack.Over, h.frames.Pack.At = over, at
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	return addonTurnPack("addon:glow")
}

// A look that asks to be drawn over Rainbow is a cue like Rainbow, the page kept through the turn, and
// never the pictures' own page; one that does not ask stays a page of its own.
func TestAddonTurnOverRainbowIsACue(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this screen")
	}
	overRainbowHost(t, addonapi.TurnBeside)
	if !cueOn() || !captionsOn() || !rainbowOn() || equalizerOn() {
		t.Errorf("over Rainbow: cue %v captions %v rainbow %v equalizer %v", cueOn(), captionsOn(), rainbowOn(), equalizerOn())
	}
	if !newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))).packOverBeside() {
		t.Error("a look beside does not move Rainbow's card aside")
	}
	if !pageIdle("replying") {
		t.Error("the page is not kept through the turn")
	}

	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	if cueOn() || rainbowOn() || !equalizerOn() || newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))).packOverBeside() {
		t.Errorf("a look of its own page: cue %v rainbow %v equalizer %v", cueOn(), rainbowOn(), equalizerOn())
	}
}

// Over Rainbow the pictures are on the page with Rainbow's card: at the right of it (beside) or over
// it (above), the page still there round them, and nothing of them where the card's words are.
func TestAddonTurnOverRainbowDraws(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this screen")
	}
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	size := image.Pt(show8Wide, show8High)
	count := func(img *image.RGBA, in image.Rectangle) (n int) {
		for y := in.Min.Y; y < in.Max.Y; y++ {
			for x := in.Min.X; x < in.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.R > 200 && c.G < 60 && c.B < 60 || c.G > 200 && c.R < 60 && c.B < 60 {
					n++
				}
			}
		}
		return n
	}
	whole := image.Rect(0, 0, size.X, size.Y)
	for _, place := range []string{addonapi.TurnBeside, addonapi.TurnAbove} {
		v := overRainbowHost(t, place)
		img := renderTurnPackOver(size, v, "rainbow", addonapi.TurnListening, "", "", start)
		all := count(img, whole)
		if all == 0 {
			t.Fatalf("%s: none of the look's pictures are on the page", place)
		}
		room := image.Rect(size.X/2, 0, size.X, size.Y) // beside: the right half
		if place == addonapi.TurnAbove {
			room = image.Rect(0, 0, size.X, size.Y/2) // above: the top half
		}
		if in := count(img, room); in != all {
			t.Errorf("%s: %d of %d of the pictures' pixels are outside their room", place, all-in, all)
		}
		if all > size.X*size.Y/3 {
			t.Errorf("%s: the pictures take %d pixels, the page is gone", place, all)
		}
	}
}

// With no shade the page round the pictures is as Rainbow alone leaves it; with a full one it is
// darker behind them.
func TestAddonTurnOverRainbowShade(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this screen")
	}
	start := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	size := image.Pt(show8Wide, show8High)
	v := overRainbowHost(t, addonapi.TurnBeside)
	sum := func(shade float64) (n int) {
		v.pack.Shade = &shade
		img := renderTurnPackOver(size, v, "rainbow", addonapi.TurnListening, "", "", start)
		for i := 0; i < len(img.Pix); i += 4 {
			n += int(img.Pix[i]) + int(img.Pix[i+1]) + int(img.Pix[i+2])
		}
		return n
	}
	if none, full := sum(0), sum(1); full >= none {
		t.Errorf("a full shade leaves the page as bright (%d) as none (%d)", full, none)
	}
}

// The device's own frames: with the look chosen, a turn drawn frame after frame by the renderer has
// the pictures on the page once Rainbow's light is up, and none of them once it has gone out.
func TestAddonTurnOverRainbowFrames(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this screen")
	}
	overRainbowHost(t, addonapi.TurnBeside)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	pics := func() (n int) { // the look's frames are plain red and plain green
		for i := 0; i < len(r.dst.Pix); i += 4 {
			p := r.dst.Pix[i : i+3]
			if p[0] > 200 && p[1] < 60 && p[2] < 60 || p[1] > 200 && p[0] < 60 && p[2] < 60 {
				n++
			}
		}
		return n
	}
	for range 30 { // a second and a half of listening
		now = now.Add(50 * time.Millisecond)
		r.draw(scene{now: now, phase: "idle", cue: "listening"})
	}
	if pics() == 0 {
		t.Fatal("the pictures are not on the page while it listens")
	}
	for range 100 { // the turn over, the light going out
		now = now.Add(50 * time.Millisecond)
		r.draw(scene{now: now, phase: "idle"})
	}
	if n := pics(); n != 0 {
		t.Errorf("%d pixels of the pictures are left after the light went out", n)
	}
}

// packPixels counts the pixels of the test look's plain red and plain green frames in img within in.
func packPixels(img *image.RGBA, in image.Rectangle) (n int) {
	for y := in.Min.Y; y < in.Max.Y; y++ {
		for x := in.Min.X; x < in.Max.X; x++ {
			if c := img.RGBAAt(x, y); c.R > 200 && c.G < 60 && c.B < 60 || c.G > 200 && c.R < 60 && c.B < 60 {
				n++
			}
		}
	}
	return n
}

// A look may be laid over any turn screen that leaves the page up, by the name the setting keeps for
// it, and over the page alone; it is then drawn as that turn screen, with or without the words. One
// that names a screen with a page of its own, or one this version does not know, is drawn on the
// turn's own page, as a look that says nothing is.
func TestAddonTurnOverNamesATurnScreen(t *testing.T) {
	for _, c := range []struct {
		over          string
		cue, captions bool
	}{
		{addonapi.TurnOverCue, true, false},
		{addonapi.TurnOverCaptions, true, true},
		{addonapi.TurnOverRainbow, hasRainbow, hasRainbow},
		{addonapi.TurnOverPage, true, false},
		{addonapi.TurnOverPlain, false, false},
		{"orb", false, false},         // a picture's own page
		{"aurora_2031", false, false}, // not a turn screen of this version's
	} {
		overHost(t, addonapi.TurnAbove, c.over, nil)
		if cueOn() != c.cue || captionsOn() != c.captions || equalizerOn() == c.cue {
			t.Errorf("over %q: cue %v captions %v equalizer %v, want cue %v captions %v", c.over, cueOn(), captionsOn(), equalizerOn(), c.cue, c.captions)
		}
	}
	// Every turn screen that leaves the page up is one a look can name: one added to the list is too.
	for style := range turnPageStyles {
		if style == "rainbow" && !hasRainbow {
			continue
		}
		if turnOverBase(style) != style {
			t.Errorf("a look cannot be laid over %q", style)
		}
	}
	turnPageStyles["aurora_2031"] = true
	turnStyles = append(turnStyles, turnStyle{"Aurora", "aurora_2031"})
	t.Cleanup(func() { delete(turnPageStyles, "aurora_2031"); turnStyles = turnStyles[:len(turnStyles)-1] })
	if turnOverBase("aurora_2031") != "aurora_2031" {
		t.Error("a turn screen added to the device is not one a look can be laid over")
	}
}

// Over the cues the pictures are on the page while the cue is up, in the device's own frames: with the
// light and the captions' strip for Cue and captions, with the light alone for Cue light, and with
// neither for the page alone; and gone with the turn.
func TestAddonTurnOverCueFrames(t *testing.T) {
	whole := image.Rect(0, 0, show8Wide, show8High)
	amberTop := func(img *image.RGBA) bool { // the cue's band along the top edge
		c := img.RGBAAt(20, 4)
		return c.R > 150 && c.G > 80 && c.B < 120
	}
	for _, c := range []struct {
		over        string
		light, text bool
	}{
		{addonapi.TurnOverCue, true, false},
		{addonapi.TurnOverCaptions, true, true},
		{addonapi.TurnOverPage, true, false}, // the listening light stays under page too
	} {
		overHost(t, addonapi.TurnBeside, c.over, nil)
		r := newRenderer(image.NewRGBA(whole))
		start := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
		cue, _, heard, reply := cueTurn("replying", "lights on", "Turned on.", captionsOn())
		r.draw(scene{now: start, since: start, phase: "idle", cue: cue, heard: heard, reply: reply})
		all := packPixels(r.dst, whole)
		if all == 0 {
			t.Fatalf("over %s: the pictures are not on the page while it answers", c.over)
		}
		if in := packPixels(r.dst, image.Rect(show8Wide/2, 0, show8Wide, show8High)); in != all {
			t.Errorf("over %s: %d of %d of the pictures' pixels are not at the right", c.over, all-in, all)
		}
		if amberTop(r.dst) != c.light {
			t.Errorf("over %s: the cue's light is on: %v", c.over, !c.light)
		}
		r.zmu.Lock()
		strip := r.captionsAt
		r.zmu.Unlock()
		if strip.Empty() == c.text {
			t.Errorf("over %s: captions drawn: %v", c.over, !c.text)
		}
		if every, ok := r.packOverEvery(scene{now: start, phase: "idle", cue: cue}); !ok || every > time.Second/2 {
			t.Errorf("over %s: the pictures are drawn again every %v (%v), not as fast as they play", c.over, every, ok)
		}
		r.draw(scene{now: start.Add(time.Second), phase: "idle"})
		if n := packPixels(r.dst, whole); n != 0 {
			t.Errorf("over %s: %d pixels of the pictures are left after the turn", c.over, n)
		}
	}
}

// A look's own place puts its pictures there, whatever its place among the words says, and keeps
// them on the screen.
func TestAddonTurnOverAt(t *testing.T) {
	whole := image.Rect(0, 0, show8Wide, show8High)
	for _, over := range []string{addonapi.TurnOverCue, addonapi.TurnOverRainbow} {
		if over == addonapi.TurnOverRainbow && !hasRainbow {
			continue
		}
		v := overHost(t, addonapi.TurnBeside, over, &addonapi.TurnAt{X: 0.2, Y: 0.3, Size: 0.25})
		img := renderTurnPackOver(whole.Size(), v, turnOverBase(over), addonapi.TurnListening, "", "", time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local))
		all := packPixels(img, whole)
		want := image.Rect(show8Wide*20/100-show8High/8-2, show8High*30/100-show8High/8-2, show8Wide*20/100+show8High/8+2, show8High*30/100+show8High/8+2)
		if in := packPixels(img, want); all == 0 || in != all {
			t.Errorf("over %s: %d of %d of the pictures' pixels are where the look put them", over, in, all)
		}
	}
	r := newRenderer(image.NewRGBA(whole))
	if b := r.packOverAt(&addonapi.TurnAt{X: 1, Y: 1, Size: 0.5}); !b.In(whole) || b.Dx() != show8High/2 {
		t.Errorf("pictures put at the corner are at %v", b)
	}
}

// The frame is drawn again for the pictures only while they move: a done look played once stops at
// its last frame, one played over and over stops after a while (an answer's captions can stay up for
// hours), and nothing is asked for once the turn is off the page.
func TestAddonTurnOverSettles(t *testing.T) {
	v := overHost(t, addonapi.TurnAbove, addonapi.TurnOverCaptions, nil)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	linger := func(at time.Time) scene {
		return scene{now: at, phase: "idle", cue: "lingering", heard: "lights on", reply: "Turned on."}
	}
	moving := func(s scene) bool {
		r.draw(s)
		_, ok := r.packOverEvery(s)
		return ok
	}
	for _, once := range []bool{true, false} {
		v.pack.Phases[addonapi.TurnDone] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: once}
		resetAddonTurnPhase()
		if !moving(linger(t0)) {
			t.Fatalf("once %v: the done look is not played", once)
		}
		later := t0.Add(turnPackLoopFor + time.Second)
		if moving(linger(later)) {
			t.Errorf("once %v: the page is still drawn again for the pictures after %v", once, later.Sub(t0))
		}
		if once && moving(linger(t0.Add(2*time.Second))) {
			t.Error("a look played once is drawn again after its last frame")
		}
	}
	if _, ok := r.packOverEvery(scene{now: t0, phase: "idle"}); ok {
		t.Error("the page is drawn again for the pictures with no turn on it")
	}
	// A page waiting on an answer gets no cue and no pictures, and asks for no frames for them.
	pin := linger(t0)
	pin.pin.open = true
	if _, ok := r.packOverEvery(pin); ok {
		t.Error("the page is drawn again for pictures it does not show")
	}
}

// packColorPixels counts red and green pixels of the test look inside in, using a lower threshold
// than packPixels so faded frames (such as Rainbow fading out) still register. A page has a few such
// pixels of its own, at the edges of its text: fewer than 100 count as none.
func packColorPixels(img *image.RGBA, in image.Rectangle) (red, green int) {
	for y := in.Min.Y; y < in.Max.Y; y++ {
		for x := in.Min.X; x < in.Max.X; x++ {
			c := img.RGBAAt(x, y)
			switch {
			case c.R > 70 && c.G < 40 && c.B < 40:
				red++
			case c.G > 70 && c.R < 40 && c.B < 40:
				green++
			}
		}
	}
	if red < 100 {
		red = 0
	}
	if green < 100 {
		green = 0
	}
	return red, green
}

// Going through Display.turnScene and Display.turnEq as frame() does, a look laid over Cue, Captions
// or Page advances through its frames instead of sticking on frame 0, starts each new phase from
// frame 0, settles a Once done look over Captions, and resets when the turn ends or a new turn begins.
func TestAddonTurnOverCueAdvancesFrames(t *testing.T) {
	whole := image.Rect(0, 0, show8Wide, show8High)
	// Under the cue's band along the top, which is drawn in a color of its own.
	right := image.Rect(show8Wide/2, show8High/8, show8Wide, show8High)
	t0 := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	for _, over := range []string{addonapi.TurnOverCue, addonapi.TurnOverCaptions, addonapi.TurnOverPage} {
		t.Run(over, func(t *testing.T) {
			v := overHost(t, addonapi.TurnBeside, over, nil)
			v.pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
			v.pack.Phases[addonapi.TurnThinking] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
			v.pack.Phases[addonapi.TurnDone] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}

			r := newRenderer(image.NewRGBA(whole))
			d := &Display{poke: make(chan struct{}, 1), r: r}
			step := func(phase, heard, reply string, at time.Time) (scene, int, int) {
				cue, outPhase, h, rep, turnOver := d.turnScene(phase, heard, reply, "")
				eq := d.turnEq(outPhase, cue, turnOver, at)
				s := scene{now: at, since: at, phase: outPhase, cue: cue, heard: h, reply: rep, turnOver: turnOver, eq: eq}
				r.draw(s)
				red, green := packColorPixels(r.dst, right)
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
}

// Over Rainbow, a look advances through listening frames, keeps advancing its done phase while
// Rainbow's light fades out after a turn ends without lingering captions, and resets once the light
// has faded out.
func TestAddonTurnOverRainbowAdvancesAndFades(t *testing.T) {
	if !hasRainbow {
		t.Skip("no Rainbow on this screen")
	}
	at := &addonapi.TurnAt{X: 0.5, Y: 0.5, Size: 0.25}
	v := overHost(t, addonapi.TurnBeside, addonapi.TurnOverRainbow, at)
	v.pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 2, Once: true}
	v.pack.Phases[addonapi.TurnDone] = addonapi.TurnPhase{Frames: []string{"red", "green"}, FPS: 10, Once: true}

	whole := image.Rect(0, 0, show8Wide, show8High)
	r := newRenderer(image.NewRGBA(whole))
	box := r.packOverAt(at)
	d := &Display{poke: make(chan struct{}, 1), r: r}
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.Local)
	step := func(phase string) (red, green int) {
		now = now.Add(40 * time.Millisecond)
		cue, outPhase, h, rep, turnOver := d.turnScene(phase, "", "", "")
		eq := d.turnEq(outPhase, cue, turnOver, now)
		r.draw(scene{now: now, since: now, phase: outPhase, cue: cue, heard: h, reply: rep, turnOver: turnOver, eq: eq})
		return packColorPixels(r.dst, box)
	}

	var red, green int
	for range 10 { // 400 ms: Rainbow's 160 ms entry ends, light is up, still on frame 0 of 2 FPS
		red, green = step("listening")
	}
	if red == 0 || green != 0 {
		t.Fatalf("listening frame 0: red=%d green=%d, want red only", red, green)
	}
	for range 15 { // +600 ms (1000 ms total, ~760 ms after entry): frame 1 of 2 FPS
		red, green = step("listening")
	}
	if green == 0 || red != 0 {
		t.Fatalf("listening frame 1: red=%d green=%d, want green only", red, green)
	}

	// Turn ends without lingering captions (canceled, quiet, or tapped away) while Rainbow fades.
	red, green = step("idle")
	if red == 0 || green != 0 {
		t.Fatalf("fade done frame 0: red=%d green=%d, want red only (light=%.3f)", red, green, d.r.rainbow.Light())
	}
	for range 3 { // +120 ms at 10 FPS: frame 1 while Rainbow light is still >= 0.01
		red, green = step("idle")
	}
	if green == 0 || red != 0 {
		t.Fatalf("fade done frame 1: red=%d green=%d, want green only (light=%.3f)", red, green, d.r.rainbow.Light())
	}

	// Once Rainbow finishes fading, one more idle step resets the phase timer.
	for range 100 {
		step("idle")
		if !d.r.rainbow.Busy() {
			break
		}
	}
	if d.r.rainbow.Busy() {
		t.Fatal("Rainbow did not finish fading")
	}
	step("idle")
	addonTurn.mu.Lock()
	p := addonTurn.phase
	addonTurn.mu.Unlock()
	if p != "" {
		t.Errorf("addonTurn.phase = %q after Rainbow faded out, want empty", p)
	}

	now = now.Add(10 * time.Second)
	for range 10 {
		red, green = step("listening")
	}
	if red == 0 || green != 0 {
		t.Fatalf("next turn listening frame 0: red=%d green=%d, want red only", red, green)
	}
}
