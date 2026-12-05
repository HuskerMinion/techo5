//go:build spot

package display

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// On the Spot either place is drawn above the words, in the turn's picture band.
func TestAddonTurnSpot(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnBeside)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	now := time.Now()
	s := roundScene{now: now, phase: "listening", eq: eqFor("listening", false, now)}
	r.turnFace(s)
	mid := turnWaveBand.Min.Add(turnWaveBand.Size().Div(2))
	if c := r.dst.RGBAAt(mid.X, mid.Y); c != packRed {
		t.Errorf("the frame in the band: %v", c)
	}
}

// If an add-on's pack is cleared after the frame chose its style, turnFace falls back to the bars
// instead of dereferencing a nil pack.
func TestAddonTurnSpotDroppedPackDoesNotCrash(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	now := time.Now()
	s := roundScene{now: now, phase: "listening", eq: eqFor("listening", false, now)}
	if s.eq.style != "addon:glow" {
		t.Fatalf("style = %q, want addon:glow", s.eq.style)
	}

	// Clear the decoded pack after eqFor already captured the add-on's style.
	addonTurn.mu.Lock()
	pack := addonTurn.packs["glow"]
	delete(addonTurn.packs, "glow")
	addonTurn.mu.Unlock()

	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, 480, 480)))
	r.turnFace(s)

	// Toggle the pack concurrently while drawing to exercise the former double-lookup race.
	done := make(chan struct{})
	go func() {
		defer close(done)
		for range 50 {
			addonTurn.mu.Lock()
			addonTurn.packs["glow"] = pack
			addonTurn.mu.Unlock()
			addonTurn.mu.Lock()
			delete(addonTurn.packs, "glow")
			addonTurn.mu.Unlock()
		}
	}()
	for range 50 {
		r.turnFace(s)
	}
	<-done
}

// On the Spot a turn2 pack centers its heading above the words, colors words (dimming at night),
// hides words when words is "none", falls back silently when its font is missing, and honors
// pack/phase fps overrides.
func TestAddonTurn2Spot(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Pack.FPS = 2
	h.frames.Pack.Heading = &addonapi.TurnHeading{
		Position: addonapi.TurnHeadingAbove,
		Phases: map[string]addonapi.TurnHeadingPhase{
			addonapi.TurnReplying: {PhaseName: true},
		},
	}
	h.frames.Pack.Words = &addonapi.TurnWords{
		HeardColor:    "#8ecae6",
		ReplyColor:    "#ffd166",
		Weight:        addonapi.TurnWeightBold,
		LetterSpacing: 2,
	}
	h.frames.Pack.Font = "No Such Installed Font"
	h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"red", "green"}},
		addonapi.TurnThinking:  {Frames: []string{"red", "green"}, FPS: 10},
	}
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	wordsBand := image.Rect(40, 276, side-40, side-20)
	scan := func(img *image.RGBA, pred func(color.RGBA) bool) (meanY float64, count int) {
		sumY := 0
		for y := wordsBand.Min.Y; y < wordsBand.Max.Y; y++ {
			for x := wordsBand.Min.X; x < wordsBand.Max.X; x++ {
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

	// Day: heading (colReplying green) sits above reply (warm yellow).
	rDay := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	fillCanvas(rDay.dst, colBackground)
	rDay.turnFace(roundScene{
		now: now, phase: "replying", heard: "Weather?", reply: "Sunny today.",
		eq: eqFor("replying", false, now),
	})
	headY, headN := scan(rDay.dst, func(c color.RGBA) bool { return c.G > 140 && c.R < 100 && c.B < 160 })
	replyY, replyN := scan(rDay.dst, func(c color.RGBA) bool { return c.R > 200 && c.G > 160 && c.B < 130 })
	if headN == 0 || replyN == 0 {
		t.Fatalf("day spot turn2: heading pixels=%d reply pixels=%d", headN, replyN)
	}
	if headY >= replyY {
		t.Errorf("spot heading mean Y %.1f is not above reply mean Y %.1f", headY, replyY)
	}

	// Night: no blue or green-dominant text pixels appear.
	rNight := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	fillCanvas(rNight.dst, colBackground)
	rNight.turnFace(roundScene{
		now: now, phase: "replying", heard: "Weather?", reply: "Sunny today.",
		eq: eqFor("replying", true, now),
	})
	_, coolN := scan(rNight.dst, func(c color.RGBA) bool { return c.G > c.R+10 || c.B > c.R+10 })
	_, warmN := scan(rNight.dst, func(c color.RGBA) bool { return c.R > 80 && c.R > c.G && c.R > c.B })
	if coolN != 0 || warmN == 0 {
		t.Errorf("night spot turn2: cool pixels=%d (want 0), warm red pixels=%d (want >0)", coolN, warmN)
	}

	// Pack fps vs phase fps override.
	v := addonTurnPack("addon:glow")
	resetAddonTurnPhase()
	turnPackFrames(v, addonapi.TurnThinking, 0, false, now)
	fThink, _ := turnPackFrames(v, addonapi.TurnThinking, 0, false, now.Add(150*time.Millisecond))
	if len(fThink) == 0 || fThink[0].RGBAAt(0, 0) != packGreen {
		t.Error("spot thinking at override fps=10 did not advance by 150ms")
	}

	// words "none" with no heading draws no words below the picture band.
	h.mu.Lock()
	h.frames.Pack.Heading = nil
	h.frames.Pack.Words = &addonapi.TurnWords{None: true}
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
	rNone := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	fillCanvas(rNone.dst, colBackground)
	rNone.turnFace(roundScene{
		now: now, phase: "replying", heard: "Weather?", reply: "Sunny today.",
		eq: eqFor("replying", false, now),
	})
	_, anyWord := scan(rNone.dst, func(c color.RGBA) bool { return c != colBackground })
	if anyWord != 0 {
		t.Errorf("spot words none drew %d lit pixels in the words band", anyWord)
	}

	// On a failed turn, a below heading (borrowed from replying during lingering) is still drawn
	// beneath the failure message.
	h.mu.Lock()
	h.frames.Pack.Heading = &addonapi.TurnHeading{
		Position: addonapi.TurnHeadingBelow,
		Phases: map[string]addonapi.TurnHeadingPhase{
			addonapi.TurnReplying: {Text: "Answering"},
		},
	}
	h.frames.Pack.Words = &addonapi.TurnWords{ReplyColor: "#ffd166"}
	h.frames.Gen++
	wantGen = h.frames.Gen
	h.mu.Unlock()
	decodeTurnPack("glow")
	deadline = time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if p := addonTurnPack("addon:glow"); p != nil && p.gen == wantGen {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	rFail := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	fillCanvas(rFail.dst, colBackground)
	rFail.turnFace(roundScene{
		now: now, phase: "lingering", heard: "Weather?", failed: "no answer",
		eq: eqFor("lingering", false, now),
	})
	failY, failN := scan(rFail.dst, func(c color.RGBA) bool { return c.R > 180 && c.G > 110 && c.B < 80 })
	belowHeadY, belowHeadN := scan(rFail.dst, func(c color.RGBA) bool { return c.G > 140 && c.R < 100 && c.B < 160 })
	if failN == 0 || belowHeadN == 0 {
		t.Fatalf("failed spot turn2 below heading: fail pixels=%d heading pixels=%d", failN, belowHeadN)
	}
	if belowHeadY <= failY {
		t.Errorf("failed spot below heading mean Y %.1f is not below failure words mean Y %.1f", belowHeadY, failY)
	}
}

// Renders the Spot golden preview screen for a turn2 look (centered heading above colored words) when
// SPOT_PREVIEW is set.
func TestAddonTurn2SpotPreview(t *testing.T) {
	previewFont(t)
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	red := h.frames.Frames["red"]
	red.Data = spotRingPNG(t, color.RGBA{105, 240, 174, 255})
	red.Key = "turn2-spot-ring"
	h.frames.Frames["red"] = red
	h.frames.Pack.FPS = 2
	h.frames.Pack.Heading = &addonapi.TurnHeading{
		Position: addonapi.TurnHeadingAbove,
		Phases: map[string]addonapi.TurnHeadingPhase{
			addonapi.TurnListening: {PhaseName: true},
			addonapi.TurnThinking:  {PhaseName: true},
			addonapi.TurnReplying:  {PhaseName: true},
		},
	}
	h.frames.Pack.Words = &addonapi.TurnWords{
		HeardColor:    "#8ecae6",
		ReplyColor:    "#ffd166",
		Weight:        addonapi.TurnWeightBold,
		LetterSpacing: 2,
	}
	h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"red"}},
	}
	setTurnStyle(nil, slices.Index(turnStyleOptions(), "Glow"))
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)

	now := time.Date(2026, 9, 16, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	newRoundRenderer(img).draw(roundScene{
		now:   now,
		phase: "replying",
		heard: "What's the weather tomorrow?",
		reply: "Tomorrow will be sunny, with a high of 74.",
		eq:    eqFor("replying", false, now),
	})
	if dir := os.Getenv("SPOT_PREVIEW"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "turn-addon-turn2-replying-spot.png"))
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
