package yzrs

import (
	"image"
	"image/color"
	"testing"
	"time"
)

var black = color.RGBA{0, 0, 0, 255}

func newTestRenderer(t *testing.T) *Renderer {
	t.Helper()
	r, err := NewRenderer()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(r.Close)
	return r
}

func jst(y int, m time.Month, d, h, min int) time.Time { return time.Date(y, m, d, h, min, 0, 0, JST) }

// busyFrames are frames that put as much on the screen as possible.
func busyFrames() []Frame {
	var out []Frame
	for _, mode := range []int{ModeClock, ModeVoice} {
		out = append(out,
			Frame{Now: jst(2026, 12, 25, 6, 30), Mode: mode, Data: View{Status: "OFFLINE / LKG"},
				Voice: PTTView{Connected: true, Phase: "IDLE"}, WakeOn: true, WakeWord: "Hey Jarvis", Standby: true,
				Weather: Weather{Condition: "partlycloudy", Temp: "12°C", Updated: jst(2026, 12, 25, 6, 20)},
				Route:   RouteNotice{Dest: "cc", Text: "とても長い文字起こしの文章をここに入れて右端まで届くか確かめる", At: jst(2026, 12, 25, 6, 29)}},
			Frame{Now: jst(2027, 4, 3, 9, 0), Mode: mode, Voice: PTTView{Connected: true, Phase: "LISTENING", Wake: true}})
	}
	return out
}

func TestTwoTabsAndTouchTargets(t *testing.T) {
	if len(Modes) != 2 || Modes[ModeClock] != "CLOCK" || Modes[ModeVoice] != "VOICE" {
		t.Fatalf("modes: %v", Modes)
	}
	for i := range Modes {
		b := NavBounds(i)
		if b.Min.X < hudLeft+hudWidth || navHit(i).Max.X > contentRight {
			t.Fatalf("tab %d is outside the left content area: %v", i, b)
		}
		if got := NavBounds(i); i > 0 && got.Min.X <= NavBounds(i-1).Max.X {
			t.Fatalf("tabs overlap: %v", got)
		}
	}
	for _, tc := range []struct {
		x, y, mode int
		ok         bool
	}{
		{306, 472, ModeClock, true}, {352, 400, ModeClock, true}, {415, 425, ModeVoice, true},
		{478, 470, ModeVoice, true}, // the gap to the right of VOICE still belongs to it
		{700, 425, 0, false},        // no third tab, nothing on the right
		{100, 425, 0, false},        // the Vault block
	} {
		if m, ok := ModeAt(tc.x, tc.y); ok != tc.ok || (ok && m != tc.mode) {
			t.Fatalf("tap %d,%d gave %d %v, want %d %v", tc.x, tc.y, m, ok, tc.mode, tc.ok)
		}
	}
	// SETUP is inside the content area and clear of the tabs.
	if !SetupAt(840, 30) || SetupAt(500, 30) || SetupAt(840, 100) {
		t.Fatal("SETUP hit area")
	}
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if _, tab := ModeAt(x, y); tab && SetupAt(x, y) {
				t.Fatalf("tab and SETUP overlap at %d,%d", x, y)
			}
		}
	}
	for _, b := range []image.Rectangle{wakeToggle, standbyToggle} {
		if b.Max.X != contentRight || b.Inset(-8).Max.X > fadeLeft {
			t.Fatalf("switch %v does not end at %d", b, contentRight)
		}
	}
}

// Nothing is drawn right of contentRight, on any tab, in any state, before the shift.
func TestNothingRightOfContentRight(t *testing.T) {
	r := newTestRenderer(t)
	for n, f := range busyFrames() {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.drawScreen(img, f)
		for y := 0; y < 480; y++ {
			for x := contentRight + 1; x < 960; x++ {
				if img.RGBAAt(x, y) != ground {
					t.Fatalf("frame %d drew at %d,%d (%v)", n, x, y, img.RGBAAt(x, y))
				}
			}
		}
		// And the content really does reach the edge area: the switches/the panel.
		reached := false
		for y := 0; y < 480 && !reached; y++ {
			for x := contentRight - 20; x <= contentRight; x++ {
				if img.RGBAAt(x, y) != ground {
					reached = true
					break
				}
			}
		}
		if !reached && f.Mode == ModeClock {
			t.Fatalf("frame %d: the garbage panel does not use the width", n)
		}
	}
}

func TestRightEdgeFadesToBlack(t *testing.T) {
	r := newTestRenderer(t)
	for n, f := range busyFrames() {
		// Every position of the pixel shift.
		for m := 0; m < 8; m++ {
			f.Now = f.Now.Truncate(time.Hour).Add(time.Duration(m) * time.Minute)
			img := image.NewRGBA(image.Rect(0, 0, 960, 480))
			r.Draw(img, f)
			for y := 0; y < 480; y++ {
				if img.RGBAAt(959, y) != black {
					t.Fatalf("frame %d minute %d: right edge is %v at y=%d", n, m, img.RGBAAt(959, y), y)
				}
				// Brightness never rises towards the edge, and is bounded by the fade.
				prev := 1 << 30
				for x := fadeLeft - 4; x < 960; x++ {
					c := img.RGBAAt(x, y)
					lum := int(c.R) + int(c.G) + int(c.B)
					if lum > prev {
						t.Fatalf("frame %d: brighter at %d,%d than the pixel to its left", n, x, y)
					}
					prev = lum
					if x >= fadeLeft {
						keep := 255 - int(edgeFade[x-fadeLeft])
						if int(c.R) > int(ground.R)*keep/255+1 || int(c.G) > int(ground.G)*keep/255+1 || int(c.B) > int(ground.B)*keep/255+1 {
							t.Fatalf("frame %d: %d,%d is %v, brighter than the faded ground", n, x, y, c)
						}
					}
				}
			}
			// The last 20 columns are nearly black.
			for x := 940; x < 960; x++ {
				if c := img.RGBAAt(x, 240); int(c.R)+int(c.G)+int(c.B) > 12 {
					t.Fatalf("frame %d: %d,240 is %v, not nearly black", n, x, c)
				}
			}
		}
	}
}

func TestPixelShift(t *testing.T) {
	seen := map[image.Point]bool{}
	prev := pixelShift(jst(2026, 12, 21, 0, 0))
	for m := 1; m < 24*60; m++ {
		p := pixelShift(jst(2026, 12, 21, 0, 0).Add(time.Duration(m) * time.Minute))
		if abs(p.X) > pixelShiftMax || abs(p.Y) > pixelShiftMax {
			t.Fatalf("shift %v beyond %d", p, pixelShiftMax)
		}
		if p == prev {
			t.Fatalf("minute %d did not move the picture", m)
		}
		seen[p] = true
		prev = p
	}
	if len(seen) < 8 {
		t.Fatalf("the shift visits only %d positions", len(seen))
	}
	// The same minute gives the same shift (no jitter within a minute).
	if pixelShift(jst(2026, 12, 21, 9, 5)) != pixelShift(jst(2026, 12, 21, 9, 5).Add(59*time.Second)) {
		t.Fatal("the shift changed inside a minute")
	}
	// Drawing: the frame is the canvas moved by the shift, and the fade stays fixed.
	r := newTestRenderer(t)
	f := busyFrames()[0]
	var shots [2]*image.RGBA
	for i, at := range []time.Time{jst(2026, 12, 25, 6, 30), jst(2026, 12, 25, 6, 31)} {
		f.Now = at
		shots[i] = image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(shots[i], f)
		d := pixelShift(at)
		canvas := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.drawScreen(canvas, f)
		for _, p := range []image.Point{{300, 200}, {120, 90}, {700, 150}, {420, 425}} {
			if shots[i].RGBAAt(p.X+d.X, p.Y+d.Y) != canvas.RGBAAt(p.X, p.Y) {
				t.Fatalf("minute %d: pixel %v is not the canvas moved by %v", i, p, d)
			}
		}
	}
	if pixelShift(jst(2026, 12, 25, 6, 30)) == pixelShift(jst(2026, 12, 25, 6, 31)) {
		t.Fatal("test minutes did not move")
	}
}

// The ground is dark, the text kinari and the accent terracotta: no large bright
// surface, and no navy bird.
func TestDarkGroundAndPalette(t *testing.T) {
	r := newTestRenderer(t)
	lum := func(c color.RGBA) int { return (299*int(c.R) + 587*int(c.G) + 114*int(c.B)) / 1000 }
	if lum(ground) > 40 {
		t.Fatalf("ground %v is not dark", ground)
	}
	for _, c := range []color.RGBA{paper, rust} {
		if lum(c) < 120 {
			t.Fatalf("%v is too dark to read on the ground", c)
		}
	}
	for n, f := range busyFrames() {
		img := image.NewRGBA(image.Rect(0, 0, 960, 480))
		r.Draw(img, f)
		bright := 0
		for y := 0; y < 480; y++ {
			for x := 0; x < 960; x++ {
				if lum(img.RGBAAt(x, y)) > 128 {
					bright++
				}
			}
		}
		// The clock digits are the largest bright thing; stay well under a fifth of the screen.
		if bright > 960*480/5 {
			t.Fatalf("frame %d has %d bright pixels", n, bright)
		}
		for _, p := range []image.Point{{5, 5}, {300, 470}, {5, 300}, {600, 60}} {
			if got := img.RGBAAt(p.X, p.Y); lum(got) > 40 {
				t.Fatalf("frame %d: %v is %v, not the dark ground", n, p, got)
			}
		}
	}
	// The tab frame of the selected tab is terracotta on a dark face.
	img := image.NewRGBA(image.Rect(0, 0, 960, 480))
	r.drawScreen(img, Frame{Now: fixtureTime, Mode: ModeVoice, Data: View{Status: "NO DATA"}})
	b := NavBounds(ModeVoice)
	if img.RGBAAt(b.Min.X+b.Dx()/2, b.Min.Y-1) != rust || lum(img.RGBAAt(b.Min.X+8, b.Min.Y+8)) > 80 {
		t.Fatal("selected tab is not a terracotta frame on a dark face")
	}
}

func TestConnectionDotAloneShowsConnection(t *testing.T) {
	r := newTestRenderer(t)
	on, off := image.NewRGBA(image.Rect(0, 0, 960, 480)), image.NewRGBA(image.Rect(0, 0, 960, 480))
	f := Frame{Now: fixtureTime, Data: View{Status: "LIVE"}, Voice: PTTView{Phase: "IDLE"}}
	r.drawScreen(off, f)
	f.Voice.Connected = true
	r.drawScreen(on, f)
	box := image.Rect(connectionDot.X-8, connectionDot.Y-8, connectionDot.X+9, connectionDot.Y+9)
	diff := 0
	for y := 0; y < 480; y++ {
		for x := 0; x < 960; x++ {
			if on.RGBAAt(x, y) != off.RGBAAt(x, y) {
				if !image.Pt(x, y).In(box) {
					t.Fatalf("connection changed pixels outside the dot at %d,%d", x, y)
				}
				diff++
			}
		}
	}
	if diff == 0 || connectionDot.X+8 > contentRight {
		t.Fatal("the connection dot is not visible or is too far right")
	}
}
