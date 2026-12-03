//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// fakeTurnHost is an add-on host with one add-on's look.
type fakeTurnHost struct {
	mu     sync.Mutex
	styles []addonhost.TurnStyle
	frames addonhost.TurnFrames
	has    bool
}

func (h *fakeTurnHost) TurnStyles() []addonhost.TurnStyle {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.styles
}

func (h *fakeTurnHost) TurnPack(string) (addonhost.TurnFrames, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.frames, h.has
}

func solidPNG(t *testing.T, c color.RGBA, side int) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = c.R, c.G, c.B, c.A
	}
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

var (
	packRed   = color.RGBA{255, 0, 0, 255}
	packGreen = color.RGBA{0, 255, 0, 255}
)

// useTurnHost puts a fake host with a red-then-green look by "Glow" in place for the test.
func useTurnHost(t *testing.T, place string) *fakeTurnHost {
	t.Helper()
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	h := &fakeTurnHost{styles: []addonhost.TurnStyle{{ID: "glow", Name: "Glow"}}}
	h.frames = addonhost.TurnFrames{Gen: 1, Pack: addonapi.TurnPack{Place: place, Phases: map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"red", "green"}, FPS: 2},
		addonapi.TurnFailed:    {Frames: []string{"green"}, FPS: 1},
	}}, Frames: map[string]serve.TurnFrameBytes{
		"red":   {Data: solidPNG(t, packRed, 60), Key: "glow/t:red"},
		"green": {Data: solidPNG(t, packGreen, 60), Key: "glow/t:green"},
	}}
	old, oldRe := addonTurnHost, turnReconnect
	addonTurnHost = func() turnHost { return h }
	turnReconnect = func() {}
	resetAddonTurn()
	t.Cleanup(func() {
		addonTurnHost, turnReconnect = old, oldRe
		resetAddonTurn()
		_ = config.Set().Screen().TurnStyle("")
	})
	return h
}

func resetAddonTurn() {
	addonTurn.mu.Lock()
	addonTurn.styles, addonTurn.stylesAt, addonTurn.packs, addonTurn.decoding = nil, time.Time{}, nil, nil
	addonTurn.scaled, addonTurn.bytes, addonTurn.phase = nil, 0, ""
	addonTurn.mu.Unlock()
}

func waitPack(t *testing.T, style string, want bool) {
	t.Helper()
	for range 200 {
		if addonTurnReady(style) == want {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("the pack ready: %v, wanted %v", !want, want)
}
