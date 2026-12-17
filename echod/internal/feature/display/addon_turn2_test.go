//go:build !dot && !spot

package display

import (
	"bytes"
	"github.com/HuskerMinion/techo5/echod/internal/lib/palette"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/image/math/fixed"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// turn2RingPNG draws a soft luminous ring with transparent surround for deterministic turn2 previews.
func turn2RingPNG(t *testing.T, c color.RGBA) []byte {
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

// meanYMatching returns the mean Y coordinate and pixel count of pixels in area matching pred.
func meanYMatching(img *image.RGBA, area image.Rectangle, pred func(color.RGBA) bool) (meanY float64, count int) {
	var sumY int
	for y := area.Min.Y; y < area.Max.Y; y++ {
		for x := area.Min.X; x < area.Max.X; x++ {
			if pred(img.RGBAAt(x, y)) {
				sumY += y
				count++
			}
		}
	}
	if count == 0 {
		return 0, 0
	}
	return float64(sumY) / float64(count), count
}

// A turn2 heading sits above or below the words as configured, and phase_name uses the device's
// translated phase names.
func TestAddonTurn2HeadingPositionAndPhaseName(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	wordsArea := image.Rect(showWide*42/100, 0, showWide, showHigh)
	isHeading := func(c color.RGBA) bool { return c.G > 160 && c.R < 150 && c.B < 160 }
	isReply := func(c color.RGBA) bool { return c.R > 190 && c.G > 160 && c.B < 100 }

	renderPos := func(pos string) (headY, replyY float64) {
		h.mu.Lock()
		h.frames.Pack.Heading = &addonapi.TurnHeading{
			Position: pos,
			Phases: map[string]addonapi.TurnHeadingPhase{
				addonapi.TurnReplying: {Text: "Answering"},
			},
		}
		h.frames.Pack.Words = &addonapi.TurnWords{ReplyColor: "#f0d040"}
		h.frames.Gen++
		wantGen := h.frames.Gen
		h.mu.Unlock()
		setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
		decodeTurnPack("glow")
		waitPack(t, "addon:glow", true)
		// Wait until the updated generation is decoded.
		deadline := time.Now().Add(time.Second)
		for time.Now().Before(deadline) {
			if p := addonTurnPack("addon:glow"); p != nil && p.gen == wantGen {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		ev := eqFor("replying", false, now)
		r.draw(scene{now: now, phase: "replying", reply: "Sunny skies today.", eq: ev})
		hy, hc := meanYMatching(r.dst, wordsArea, isHeading)
		ry, rc := meanYMatching(r.dst, wordsArea, isReply)
		if hc == 0 || rc == 0 {
			t.Fatalf("pos %s: heading pixels=%d, reply pixels=%d", pos, hc, rc)
		}
		return hy, ry
	}

	aboveHeadY, aboveReplyY := renderPos(addonapi.TurnHeadingAbove)
	if aboveHeadY >= aboveReplyY {
		t.Errorf("above: heading mean Y %.1f is not above reply mean Y %.1f", aboveHeadY, aboveReplyY)
	}
	belowHeadY, belowReplyY := renderPos(addonapi.TurnHeadingBelow)
	if belowHeadY <= belowReplyY {
		t.Errorf("below: heading mean Y %.1f is not below reply mean Y %.1f", belowHeadY, belowReplyY)
	}

	// Device-translated phase names resolve through the locale catalog.
	p := addonapi.TurnPack{
		Heading: &addonapi.TurnHeading{
			Phases: map[string]addonapi.TurnHeadingPhase{
				addonapi.TurnListening: {PhaseName: true},
				addonapi.TurnThinking:  {PhaseName: true},
				addonapi.TurnReplying:  {PhaseName: true},
			},
		},
	}
	if got := turnPackHeading(&p, addonapi.TurnListening); got != tr("turn_phase_listening") || got == "" {
		t.Errorf("listening heading = %q, want %q", got, tr("turn_phase_listening"))
	}
	if got := turnPackHeading(&p, addonapi.TurnThinking); got != tr("turn_phase_thinking") || got == "" {
		t.Errorf("thinking heading = %q, want %q", got, tr("turn_phase_thinking"))
	}
	if got := turnPackHeading(&p, addonapi.TurnReplying); got != tr("turn_phase_replying") || got == "" {
		t.Errorf("replying heading = %q, want %q", got, tr("turn_phase_replying"))
	}
	if got := turnPackHeading(&p, "lingering"); got != tr("turn_phase_replying") {
		t.Errorf("lingering heading = %q, want replying heading %q", got, tr("turn_phase_replying"))
	}
	if got := turnPackHeading(&p, addonapi.TurnDone); got != tr("turn_phase_replying") {
		t.Errorf("done heading = %q, want replying heading %q", got, tr("turn_phase_replying"))
	}
}

// A turn2 pack styles word colors (dimmed to warm red at night), bold weight, letter spacing, and
// vertical alignment beside the picture.
func TestAddonTurn2WordsColorNightWeightSpacingAlign(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	wordsArea := image.Rect(showWide*42/100, 0, showWide, showHigh)

	makeView := func(w *addonapi.TurnWords) *turnPackView {
		tf := addonhost.TurnFrames{
			Gen: 1,
			Pack: addonapi.TurnPack{
				Place: addonapi.TurnBeside,
				Words: w,
				Phases: map[string]addonapi.TurnPhase{
					addonapi.TurnListening: {Frames: []string{"red"}, FPS: 1},
				},
			},
			Frames: map[string]serve.TurnFrameBytes{
				"red": {Data: turn2RingPNG(t, packRed), Key: "r"},
			},
		}
		v := decodeTurnFrames("test", tf)
		if v == nil {
			t.Fatal("decodeTurnFrames returned nil")
		}
		return v
	}

	// Colors by day and dimming at night.
	vCol := makeView(&addonapi.TurnWords{HeardColor: "#33ccff", ReplyColor: "#55ee77"})
	rDay := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rDay.packTurnWith(scene{
		now: now, phase: "replying", heard: "Weather?", reply: "Sunny today.",
		eq: &eqView{phase: "replying", night: false},
	}, vCol)
	_, cyanN := meanYMatching(rDay.dst, wordsArea, func(c color.RGBA) bool { return c.B > 170 && c.R < 100 })
	_, greenN := meanYMatching(rDay.dst, wordsArea, func(c color.RGBA) bool { return c.G > 170 && c.R < 120 })
	if cyanN == 0 || greenN == 0 {
		t.Fatalf("day colors missing: cyan=%d green=%d", cyanN, greenN)
	}

	rNight := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rNight.packTurnWith(scene{
		now: now, phase: "replying", heard: "Weather?", reply: "Sunny today.",
		eq: &eqView{phase: "replying", night: true},
	}, vCol)
	_, coolNight := meanYMatching(rNight.dst, wordsArea, func(c color.RGBA) bool { return c.G > c.R+10 || c.B > c.R+10 })
	_, redNight := meanYMatching(rNight.dst, wordsArea, func(c color.RGBA) bool { return c.R > 80 && c.R > c.G && c.R > c.B })
	if coolNight != 0 || redNight == 0 {
		t.Errorf("night dimming: cool pixels=%d (want 0), warm red pixels=%d (want >0)", coolNight, redNight)
	}

	// Letter spacing widens rendered text.
	rSp0 := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	if rSp0.widthSpaced(rSp0.body, "Sunny day", 6) <= rSp0.widthSpaced(rSp0.body, "Sunny day", 0) {
		t.Error("widthSpaced with spacing 6 is not wider than spacing 0")
	}
	vSp0 := makeView(&addonapi.TurnWords{LetterSpacing: 0})
	vSp6 := makeView(&addonapi.TurnWords{LetterSpacing: 6})
	rSp0.packTurnWith(scene{now: now, phase: "replying", reply: "Sunny", eq: &eqView{phase: "replying"}}, vSp0)
	rSp6 := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rSp6.packTurnWith(scene{now: now, phase: "replying", reply: "Sunny", eq: &eqView{phase: "replying"}}, vSp6)
	maxX := func(img *image.RGBA) int {
		mx := 0
		for y := wordsArea.Min.Y; y < wordsArea.Max.Y; y++ {
			for x := wordsArea.Min.X; x < wordsArea.Max.X; x++ {
				if c := img.RGBAAt(x, y); c.R > 100 && x > mx {
					mx = x
				}
			}
		}
		return mx
	}
	if maxX(rSp6.dst) <= maxX(rSp0.dst) {
		t.Errorf("letter_spacing=6 rightmost X (%d) is not past spacing=0 (%d)", maxX(rSp6.dst), maxX(rSp0.dst))
	}

	// Bold weight draws heavier strokes than regular weight.
	vReg := makeView(&addonapi.TurnWords{Weight: addonapi.TurnWeightRegular})
	vBold := makeView(&addonapi.TurnWords{Weight: addonapi.TurnWeightBold})
	rReg := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rBold := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rReg.packTurnWith(scene{now: now, phase: "replying", reply: "Sunny skies", eq: &eqView{phase: "replying"}}, vReg)
	rBold.packTurnWith(scene{now: now, phase: "replying", reply: "Sunny skies", eq: &eqView{phase: "replying"}}, vBold)
	lit := func(c color.RGBA) bool { return c.R > 120 || c.G > 120 || c.B > 120 }
	_, regN := meanYMatching(rReg.dst, wordsArea, lit)
	_, boldN := meanYMatching(rBold.dst, wordsArea, lit)
	if boldN <= regN {
		t.Errorf("bold weight drew %d lit pixels, not more than regular (%d)", boldN, regN)
	}

	// Vertical align in TurnBeside moves the words band top < center < bottom.
	alignY := func(align string) float64 {
		v := makeView(&addonapi.TurnWords{Align: align})
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.packTurnWith(scene{now: now, phase: "replying", reply: "Hello", eq: &eqView{phase: "replying"}}, v)
		my, n := meanYMatching(r.dst, wordsArea, lit)
		if n == 0 {
			t.Fatalf("align %s drew no text pixels", align)
		}
		return my
	}
	topY, centerY, bottomY := alignY(addonapi.TurnAlignTop), alignY(addonapi.TurnAlignCenter), alignY(addonapi.TurnAlignBottom)
	if !(topY < centerY && centerY < bottomY) {
		t.Errorf("align mean Y: top=%.1f center=%.1f bottom=%.1f, want top < center < bottom", topY, centerY, bottomY)
	}
}

// words "none" suppresses heard and answer text both on the turn page and over Cue and captions.
func TestAddonTurn2WordsNone(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	h.frames.Pack.Words = &addonapi.TurnWords{None: true}
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	r.draw(scene{
		now: now, phase: "replying", heard: "Lights on", reply: "Turned on.",
		eq: eqFor("replying", false, now),
	})
	for y := 0; y < showHigh; y++ {
		for x := 0; x < showWide; x++ {
			c := r.dst.RGBAAt(x, y)
			if c != eqGround && c != packRed {
				t.Fatalf("words none drew unexpected pixel %v at (%d,%d)", c, x, y)
			}
		}
	}

	// Over captions, words "none" suppresses the captions strip while still showing the picture.
	h.mu.Lock()
	h.frames.Pack.Over = addonapi.TurnOverCaptions
	h.frames.Gen++
	wantGen := h.frames.Gen
	h.mu.Unlock()
	decodeTurnPack("glow")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if p := addonTurnPack("addon:glow"); p != nil && p.gen == wantGen {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	r2 := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	cue, _, heard, reply := cueTurn("replying", "Lights on", "Turned on.", captionsOn())
	r2.draw(scene{now: now, since: now, phase: "idle", cue: cue, heard: heard, reply: reply})
	r2.zmu.Lock()
	strip := r2.captionsAt
	r2.zmu.Unlock()
	if !strip.Empty() {
		t.Errorf("words none over captions still drew captions strip %v", strip)
	}
}

// An installed font named by a turn2 pack is used when present, and an unknown font name falls back
// silently to the device's own font.
func TestAddonTurn2FontInstalledAndFallback(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	ownFontDir(t)
	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))

	installedPack := addonapi.TurnPack{Font: "Comic Neue"}
	faces := turnPackFaces(r.faceKey(), &installedPack, r.s(34), r.s(42))
	if faces.body == nil || faces.body == r.body {
		t.Error("installed Comic Neue font was not loaded for turn2 pack")
	}

	missingPack := addonapi.TurnPack{Font: "No Such Installed Font"}
	fallback := turnPackFaces(r.faceKey(), &missingPack, r.s(34), r.s(42))
	if fallback.body != nil {
		t.Error("missing font did not fall back silently to the renderer's own face")
	}

	// Rendering with the missing font still draws readable words cleanly.
	v := decodeTurnFrames("test", addonhost.TurnFrames{
		Gen: 1,
		Pack: addonapi.TurnPack{
			Place: addonapi.TurnBeside,
			Font:  "No Such Installed Font",
			Phases: map[string]addonapi.TurnPhase{
				addonapi.TurnListening: {Frames: []string{"red"}, FPS: 1},
			},
		},
		Frames: map[string]serve.TurnFrameBytes{
			"red": {Data: turn2RingPNG(t, packRed), Key: "r"},
		},
	})
	r.packTurnWith(scene{now: now, phase: "replying", reply: "Fallback works.", eq: &eqView{phase: "replying"}}, v)
	_, litN := meanYMatching(r.dst, image.Rect(showWide*42/100, 0, showWide, showHigh), func(c color.RGBA) bool {
		return c.R > 120 && c.G > 120 && c.B > 120
	})
	if litN == 0 {
		t.Error("missing font fallback drew no words")
	}
}

// Hebrew and Arabic replies ignore letter spacing so reordering and shaping are preserved, and in
// the Show beside layout RTL lines are right-aligned against the right margin.
func TestAddonTurn2RTLNoSpacingAndBesideRightAlign(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)

	makeView := func(spacing int) *turnPackView {
		v := decodeTurnFrames("test", addonhost.TurnFrames{
			Gen: 1,
			Pack: addonapi.TurnPack{
				Place: addonapi.TurnBeside,
				Words: &addonapi.TurnWords{LetterSpacing: spacing},
				Phases: map[string]addonapi.TurnPhase{
					addonapi.TurnListening: {Frames: []string{"red"}, FPS: 1},
				},
			},
			Frames: map[string]serve.TurnFrameBytes{
				"red": {Data: turn2RingPNG(t, packRed), Key: "r"},
			},
		})
		if v == nil {
			t.Fatal("decodeTurnFrames returned nil")
		}
		return v
	}

	rMeasure := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	v0, v6 := makeView(0), makeView(6)
	for name, reply := range map[string]string{
		"hebrew": "שלום עולם",
		"arabic": "مرحبا بالعالم",
	} {
		if w0, w6 := rMeasure.widthSpaced(rMeasure.body, reply, 0), rMeasure.widthSpaced(rMeasure.body, reply, 6); w0 != w6 {
			t.Errorf("%s: widthSpaced spacing=6 (%d) differs from spacing=0 (%d)", name, w6, w0)
		}
		r0 := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r6 := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		s := scene{now: now, phase: "replying", reply: reply, eq: &eqView{phase: "replying"}}
		r0.packTurnWith(s, v0)
		r6.packTurnWith(s, v6)
		if !bytes.Equal(r0.dst.Pix, r6.dst.Pix) {
			t.Errorf("%s: letter_spacing=6 changed rendered pixels", name)
		}
	}

	// In TurnBeside, a short RTL reply sits against the right margin rather than left beside the picture.
	rRTL := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	rRTL.packTurnWith(scene{now: now, phase: "replying", reply: "שלום", eq: &eqView{phase: "replying"}}, v0)
	left := showWide*42/100 + rRTL.s(24)
	midX := (left + (showWide - rRTL.margin)) / 2
	var sumX, litN int
	for y := 0; y < showHigh; y++ {
		for x := left; x < showWide; x++ {
			if c := rRTL.dst.RGBAAt(x, y); c.R > 120 && c.G > 120 && c.B > 120 {
				sumX += x
				litN++
			}
		}
	}
	if litN == 0 {
		t.Fatal("beside Hebrew reply drew no lit pixels")
	}
	if meanX := sumX / litN; meanX <= midX {
		t.Errorf("beside Hebrew reply mean X = %d, want right of words midpoint %d", meanX, midX)
	}
}

// On a Show over-page look with words "none" and no heading, a failed turn still reserves the strip
// so the failure line is not drawn over the pictures; captionsPack uses the same night test as the
// pictures and preserves chosen colors over photos.
func TestAddonTurn2OverPageFailedNightAndChosenColor(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	// It draws at night and changes the palette; the screens drawn after it must not see either.
	pw, pa, pc, pd, pe := walnut, amber, cream, dim, ember
	t.Cleanup(func() {
		_ = config.Set().Screen().Night("")
		walnut, amber, cream, dim, ember = pw, pa, pc, pd, pe
	})
	h.has = true
	h.frames.Pack.Over = addonapi.TurnOverCaptions
	h.frames.Pack.Words = &addonapi.TurnWords{None: true}
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	day := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	rFail := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	rFail.draw(scene{now: day, since: day, phase: "idle", cue: "lingering", failed: "no answer"})
	rFail.zmu.Lock()
	strip := rFail.captionsAt
	rFail.zmu.Unlock()
	if strip.Empty() {
		t.Fatal("failed over-page words none turn drew no captions strip")
	}
	if overlap := packPixels(rFail.dst, strip); overlap != 0 {
		t.Errorf("failed over-page words none drew %d pack pixels inside the failure strip %v", overlap, strip)
	}
	if above := packPixels(rFail.dst, image.Rect(0, 0, show8Wide, strip.Min.Y)); above == 0 {
		t.Error("failed over-page words none drew no pack pixels above the strip")
	}

	// Night hours (nightNow) dim captionsPack colors and heading even when redClockFace is false.
	if err := config.Set().Screen().Night("22-6"); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.frames.Pack.Heading = &addonapi.TurnHeading{
		Phases: map[string]addonapi.TurnHeadingPhase{
			addonapi.TurnReplying: {Text: "Answering"},
		},
	}
	h.frames.Pack.Words = &addonapi.TurnWords{ReplyColor: "#33ccff"}
	h.frames.Gen++
	wantGen := h.frames.Gen
	h.mu.Unlock()
	decodeTurnPack("glow")
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if p := addonTurnPack("addon:glow"); p != nil && p.gen == wantGen {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	nightAt := time.Date(2026, 9, 16, 2, 0, 0, 0, time.Local)
	rNight := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	rNight.draw(scene{now: nightAt, since: nightAt, phase: "idle", cue: "replying", reply: "Sunny today."})
	rNight.zmu.Lock()
	nStrip := rNight.captionsAt
	rNight.zmu.Unlock()
	if nStrip.Empty() {
		t.Fatal("night captionsPack drew no strip")
	}
	_, coolN := meanYMatching(rNight.dst, nStrip, func(c color.RGBA) bool { return c.G > c.R+10 || c.B > c.R+10 })
	_, warmN := meanYMatching(rNight.dst, nStrip, func(c color.RGBA) bool { return c.R > 80 && c.R > c.G && c.R > c.B })
	if coolN != 0 || warmN == 0 {
		t.Errorf("night captionsPack: cool pixels=%d (want 0), warm red pixels=%d (want >0)", coolN, warmN)
	}

	// Over a photo, a pack's chosen color matching dim is drawn verbatim via chosenColor rather than
	// rewritten to cream by overPhotoColor.
	if err := config.Set().Screen().Night(""); err != nil {
		t.Fatal(err)
	}
	// The default palette, as the neighbors leave it, not current(): that follows the time of day
	// and would leave every later screen in another palette.
	applyTheme(themes[themeIndex(palette.Presets[0].Name)])
	rPhoto := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	fillCanvas(rPhoto.dst, color.RGBA{0, 0, 0, 255})
	rPhoto.over.photo = image.NewRGBA(rPhoto.dst.Rect)
	rPhoto.over.ground = color.RGBA{0, 0, 0, 255}
	vDim := &turnPackView{
		pack: addonapi.TurnPack{
			Place: addonapi.TurnAbove,
			Over:  addonapi.TurnOverCaptions,
			Words: &addonapi.TurnWords{ReplyColor: hex(dim)},
		},
	}
	rPhoto.captionsPack(scene{now: day, cue: "replying"}, vDim, "Chosen dim", true)
	rPhoto.over.photo = nil
	rPhoto.zmu.Lock()
	pStrip := rPhoto.captionsAt
	rPhoto.zmu.Unlock()
	_, dimN := meanYMatching(rPhoto.dst, pStrip, func(c color.RGBA) bool { return c.R >= 80 && c.R <= dim.R+2 && c.G <= dim.G+2 && c.B <= dim.B+2 })
	_, brightN := meanYMatching(rPhoto.dst, pStrip, func(c color.RGBA) bool { return c.R > dim.R+20 })
	if dimN == 0 || brightN != 0 {
		t.Errorf("over-photo chosenColor(dim): dim pixels=%d (want >0), rewritten bright pixels=%d (want 0)", dimN, brightN)
	}
}

// Removing an owner-installed font falls back to the screen's own font (baseKey) rather than
// fonts.Go, and spaced width and wrapped lines follow the cached fast paths.
func TestAddonTurn2FontRemovalFallbackAndSpacedCache(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Screen().Font("inter"); err != nil {
		t.Fatal(err)
	}
	ownFontDir(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	if r.faceKey().name != "inter" {
		t.Fatalf("screen font = %q, want inter", r.faceKey().name)
	}
	pack := addonapi.TurnPack{
		Font:  "Comic Neue",
		Words: &addonapi.TurnWords{Weight: addonapi.TurnWeightBold},
	}
	f1 := turnPackFaces(r.faceKey(), &pack, r.s(34), r.s(42))
	f2 := turnPackFaces(r.faceKey(), &pack, r.s(34), r.s(42))
	if f1.body == nil || f1.body != f2.body {
		t.Fatal("turnPackFaces did not cache faces across frames")
	}

	// Remove the owner font: fallback must be baseKey (Inter, a *fonts.Stack), not fonts.Go.
	if err := fonts.RemoveOwn("extra.ttf"); err != nil {
		t.Fatal(err)
	}
	fAfter := turnPackFaces(r.faceKey(), &pack, r.s(34), r.s(42))
	if fAfter.body == nil || fAfter.body == f1.body {
		t.Fatal("removed owner font was not replaced")
	}
	if _, ok := fAfter.body.(*fonts.Stack); !ok {
		t.Errorf("removed owner font fell back to %T instead of baseKey (Inter *fonts.Stack)", fAfter.body)
	}
	interBold := r.faceKey().face(true, float64(r.s(42)))
	const sample = "The quick brown fox 12345"
	if got, want := fonts.MeasureString(fAfter.body, sample), fonts.MeasureString(interBold, sample); got != want {
		t.Errorf("fallback face measure = %v, want baseKey Inter bold %v", got, want)
	}

	// Spaced width matches MeasureString(s) + gap*(pieces-1) with combining marks kept attached.
	const accented = "Cafe\u0301"
	wantW := (fonts.MeasureString(r.body, accented) + fixed.I(4*3)).Ceil()
	if gotW := r.widthSpaced(r.body, accented, 4); gotW != wantW {
		t.Errorf("widthSpaced(%q, 4) = %d, want %d", accented, gotW, wantW)
	}

	// wrapSpaced caches wrapped lines per (text, face, maxW, spacing).
	const sentence = "Tomorrow will be sunny and warm all afternoon."
	w1 := r.wrapSpaced(r.body, sentence, 240, 2)
	w2 := r.wrapSpaced(r.body, sentence, 240, 2)
	if len(w1) < 2 || len(w1) != len(w2) || &w1[0] != &w2[0] {
		t.Errorf("wrapSpaced did not reuse cached slice: %v vs %v", w1, w2)
	}
}

// Pack-level fps is inherited by phases that omit fps, and overridden per phase when set.
func TestAddonTurn2PackAndPhaseFPS(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Pack.FPS = 2
	h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"red", "green"}},
		addonapi.TurnThinking:  {Frames: []string{"red", "green"}, FPS: 10},
		addonapi.TurnDone:      {Frames: []string{"red", "green"}, Once: true},
	}
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	v := addonTurnPack("addon:glow")
	t0 := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)

	resetAddonTurnPhase()
	turnPackFrames(v, addonapi.TurnListening, 0, false, t0)
	fList, _ := turnPackFrames(v, addonapi.TurnListening, 0, false, t0.Add(150*time.Millisecond))
	if len(fList) == 0 || fList[0].RGBAAt(0, 0) != packRed {
		t.Error("listening at pack fps=2 advanced too early at 150ms")
	}

	resetAddonTurnPhase()
	turnPackFrames(v, addonapi.TurnThinking, 0, false, t0)
	fThink, _ := turnPackFrames(v, addonapi.TurnThinking, 0, false, t0.Add(150*time.Millisecond))
	if len(fThink) == 0 || fThink[0].RGBAAt(0, 0) != packGreen {
		t.Error("thinking at phase override fps=10 did not advance by 150ms")
	}

	every, ok := turnPackEvery("addon:glow")
	if !ok || every != 100*time.Millisecond {
		t.Errorf("turnPackEvery = %v (%v), want 100ms", every, ok)
	}

	resetAddonTurnPhase()
	ev := &eqView{style: "addon:glow", phase: "lingering"}
	turnPackFrames(v, addonapi.TurnDone, 0, false, t0)
	if turnPackSettled(ev, false, t0.Add(200*time.Millisecond)) {
		t.Error("done Once at pack fps=2 settled too early")
	}
	if !turnPackSettled(ev, false, t0.Add(600*time.Millisecond)) {
		t.Error("done Once at pack fps=2 did not settle after its last frame")
	}
}

// Renders golden preview screens of a turn2 look (heading above words, colored bold words) on Show 5
// and Show 8 when SHOW_PREVIEW is set.
func TestAddonTurn2Preview(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	previewFont(t)

	tf := addonhost.TurnFrames{
		Gen: 1,
		Pack: addonapi.TurnPack{
			Place: addonapi.TurnBeside,
			FPS:   2,
			Heading: &addonapi.TurnHeading{
				Position: addonapi.TurnHeadingAbove,
				Phases: map[string]addonapi.TurnHeadingPhase{
					addonapi.TurnListening: {PhaseName: true},
					addonapi.TurnThinking:  {PhaseName: true},
					addonapi.TurnReplying:  {PhaseName: true},
				},
			},
			Words: &addonapi.TurnWords{
				HeardColor:    "#8ecae6",
				ReplyColor:    "#ffd166",
				Weight:        addonapi.TurnWeightBold,
				LetterSpacing: 2,
				Align:         addonapi.TurnAlignCenter,
			},
			Phases: map[string]addonapi.TurnPhase{
				addonapi.TurnListening: {Frames: []string{"ring"}},
			},
		},
		Frames: map[string]serve.TurnFrameBytes{
			"ring": {Data: turn2RingPNG(t, color.RGBA{105, 240, 174, 255}), Key: "turn2-ring"},
		},
	}
	v := decodeTurnFrames("preview", tf)
	if v == nil {
		t.Fatal("decodeTurnFrames returned nil")
	}

	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	level := make([]float64, eqBands)
	for i := range level {
		level[i] = 0.55
	}
	for _, sc := range []struct {
		name string
		w, h int
	}{
		{"turn-addon-turn2-replying-show5", showWide, showHigh},
		{"turn-addon-turn2-replying-show8", show8Wide, show8High},
	} {
		resetAddonTurnPhase()
		img := image.NewRGBA(image.Rect(0, 0, sc.w, sc.h))
		s := scene{
			now:   now,
			phase: "replying",
			heard: "What's the weather tomorrow?",
			reply: "Tomorrow will be sunny, with a high of 74 and a low of 51.",
			eq:    &eqView{phase: "replying", level: level, peak: level},
		}
		newRenderer(img).packTurnWith(s, v)
		if dir := os.Getenv("SHOW_PREVIEW"); dir != "" {
			f, err := os.Create(filepath.Join(dir, sc.name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			err = png.Encode(f, img)
			f.Close()
			if err != nil {
				t.Fatal(err)
			}
		}
	}
}

// A pack asks to be drawn as often as its fastest phase plays, up to the frame rate the format allows,
// and not at the bars' pace at most.
func TestTurnPackEveryFollowsTheFastestPhase(t *testing.T) {
	for _, fps := range []int{10, 24, addonapi.MaxTurnFPS} {
		h := useTurnHost(t, addonapi.TurnAbove)
		h.has = true
		h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
			addonapi.TurnListening: {Frames: []string{"red", "green"}, FPS: 2},
			addonapi.TurnThinking:  {Frames: []string{"red", "green"}, FPS: fps},
		}
		setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
		decodeTurnPack("glow")
		waitPack(t, "addon:glow", true)
		every, ok := turnPackEvery("addon:glow")
		if want := time.Second / time.Duration(fps); !ok || every != want {
			t.Errorf("fps %d: turnPackEvery = %v (%v), want %v", fps, every, ok, want)
		}
	}
}

// A phase that follows the voice is drawn ten a second, or as often as its phase or the pack asks for.
func TestTurnPackEveryFollowsTheVoiceAtTheRateAsked(t *testing.T) {
	for _, c := range []struct {
		name string
		fps  int
		want time.Duration
	}{
		{"none asked", 0, 100 * time.Millisecond},
		{"slower than ten", 4, 100 * time.Millisecond},
		{"24", 24, time.Second / 24},
		{"stray, past the most", 1_000_000_001, time.Second / addonapi.MaxTurnFPS}, // turn1 packs may carry one
	} {
		h := useTurnHost(t, addonapi.TurnAbove)
		h.has = true
		h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
			addonapi.TurnListening: {Loud: []string{"red", "green"}, FPS: c.fps},
		}
		setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
		decodeTurnPack("glow")
		waitPack(t, "addon:glow", true)
		if every, ok := turnPackEvery("addon:glow"); !ok || every != c.want {
			t.Errorf("%s: turnPackEvery = %v (%v), want %v", c.name, every, ok, c.want)
		}
	}
}
