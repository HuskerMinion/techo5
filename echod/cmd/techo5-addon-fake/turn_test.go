package main

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"math/rand/v2"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// noisePNG is a frame that does not compress, so it passes the 64 KB of an ordinary message.
func noisePNG(t *testing.T, side int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	r := rand.New(rand.NewPCG(1, 2))
	for i := range img.Pix {
		img.Pix[i] = byte(r.IntN(256))
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A turn look goes over the socket as a device takes it: a frame past 64 KB, then the pack.
func TestTheFakeTakesATurnLook(t *testing.T) {
	c, _, out, _ := fakeWith(t, `"turn.style"`, "show")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	big := noisePNG(t, 200)
	if len(big) <= addonapi.MaxMessage {
		t.Fatalf("the frame is only %d bytes", len(big))
	}
	if _, err := c.PutTurnFrame(ctx, "glow", big); err != nil {
		t.Fatal(err)
	}
	if _, err := c.PutTurnFrame(ctx, "dim", noisePNG(t, 20)); err != nil {
		t.Fatal(err)
	}
	if err := c.SetTurnPack(ctx, addonapi.TurnPack{Place: addonapi.TurnAbove, Phases: map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"glow", "dim"}, FPS: 4},
	}}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the turn look is set: above, 2 frames")
	// The same look over the Rainbow turn screen, and one a device would refuse.
	shade := 0.8
	if err := c.SetTurnPack(ctx, addonapi.TurnPack{Place: addonapi.TurnBeside, Over: addonapi.TurnOverRainbow, Shade: &shade,
		Phases: map[string]addonapi.TurnPhase{addonapi.TurnListening: {Frames: []string{"glow"}, FPS: 1}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the turn look is set: beside over rainbow, 1 frames")
	if err := c.SetTurnPack(ctx, addonapi.TurnPack{Place: addonapi.TurnAbove, Over: "Rain bow",
		Phases: map[string]addonapi.TurnPhase{addonapi.TurnListening: {Frames: []string{"glow"}, FPS: 1}},
	}); err == nil {
		t.Error("a look over something misspelt was taken")
	}
	if err := c.ClearTurnPack(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the turn look is gone")
}

// A Dot takes frames and lets them go, and keeps a look's ring.
func TestTheFakeDotKeepsTheRing(t *testing.T) {
	c, _, out, _ := fakeWith(t, `"turn.style"`, "dot")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := c.PutTurnFrame(ctx, "glow", noisePNG(t, 20)); err != nil {
		t.Fatalf("a turn frame on a Dot: %v", err)
	}
	ring := []string{"4fc3f7", "000000", "000000", "000000", "000000", "000000", "000000", "000000", "000000", "000000", "000000", "000000"}
	if err := c.SetTurnPack(ctx, addonapi.TurnPack{Place: addonapi.TurnAbove,
		Phases: map[string]addonapi.TurnPhase{addonapi.TurnListening: {Frames: []string{"glow"}, FPS: 1}},
		Ring:   map[string]addonapi.TurnRing{addonapi.TurnListening: {Frames: [][]string{ring}, FPS: 4}},
	}); err != nil {
		t.Fatal(err)
	}
	waitFor(t, out, "the ring look is set: listening 1 frames at 4 a second, thinking (borrowed)")
}
