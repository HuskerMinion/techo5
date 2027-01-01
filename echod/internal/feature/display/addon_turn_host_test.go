//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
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
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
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
	addonTurn.scaled, addonTurn.bytes, addonTurn.phase, addonTurn.since = nil, 0, "", time.Time{}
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

// sequenceTurnHost returns a different style list on each TurnStyles call so tests can catch
// operations that fetch the list more than once.
type sequenceTurnHost struct {
	mu    sync.Mutex
	lists [][]addonhost.TurnStyle
	calls int
}

func (h *sequenceTurnHost) TurnStyles() []addonhost.TurnStyle {
	h.mu.Lock()
	defer h.mu.Unlock()
	i := h.calls
	h.calls++
	if i >= len(h.lists) {
		return nil
	}
	return h.lists[i]
}

func (h *sequenceTurnHost) TurnPack(string) (addonhost.TurnFrames, bool) {
	return addonhost.TurnFrames{}, false
}

// currentTurnStyle and turnStyleSelect's OnCommand take one snapshot of the styles list, so a list
// that shrinks or reorders between calls never panics or saves a different add-on.
func TestTurnStyleSingleSnapshot(t *testing.T) {
	useTurnHost(t, addonapi.TurnAbove)
	oldFor := turnStylesFor
	turnStylesFor = 0
	t.Cleanup(func() { turnStylesFor = oldFor })

	sh := &sequenceTurnHost{
		lists: [][]addonhost.TurnStyle{
			{{ID: "alpha", Name: "Alpha"}, {ID: "glow", Name: "Glow"}},
			nil,
		},
	}
	addonTurnHost = func() turnHost { return sh }
	if err := config.Set().Screen().TurnStyle("addon:glow"); err != nil {
		t.Fatal(err)
	}
	got := currentTurnStyle()
	if got.label != "Glow" || got.value != "addon:glow" || sh.calls != 1 {
		t.Fatalf("currentTurnStyle = %+v (calls=%d), want Glow in 1 call", got, sh.calls)
	}

	// Build the select with a stable list, then switch to a host whose second call substitutes Beta
	// at Glow's index: OnCommand must still save Glow.
	sh.mu.Lock()
	sh.lists = [][]addonhost.TurnStyle{
		{{ID: "alpha", Name: "Alpha"}, {ID: "glow", Name: "Glow"}},
		{{ID: "alpha", Name: "Alpha"}, {ID: "glow", Name: "Glow"}},
		{{ID: "alpha", Name: "Alpha"}, {ID: "beta", Name: "Beta"}},
	}
	sh.calls = 0
	sh.mu.Unlock()
	sel := turnStyleSelect(func() {})
	sh.mu.Lock()
	before := sh.calls
	sh.mu.Unlock()
	sel.OnCommand("Glow")
	if got := config.Get().Screen.TurnStyle; got != "addon:glow" {
		t.Errorf("OnCommand saved %q, want addon:glow", got)
	}
	if sel.Get() != "Glow" {
		t.Errorf("select shows %q, want Glow", sel.Get())
	}
	if sh.calls-before != 1 {
		t.Errorf("OnCommand read TurnStyles %d times, want 1", sh.calls-before)
	}
}

// After a reboot Restore runs before add-ons load, leaving Turn screen on Classic; once add-ons load
// (or are removed), TurnStylesChanged refreshes the options immediately and re-Sets the select's value.
func TestAddonTurnSelectRestoresAfterAddonsLoad(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.styles = nil
	if err := config.Set().Screen().TurnStyle("addon:glow"); err != nil {
		t.Fatal(err)
	}
	asked := 0
	turnReconnect = func() { asked++ }
	sel := turnStyleSelect(func() {})
	opts := component.NewOptions(sel)
	addonTurn.mu.Lock()
	addonTurn.opts = opts
	addonTurn.mu.Unlock()
	t.Cleanup(func() { addonTurn.mu.Lock(); addonTurn.opts = nil; addonTurn.mu.Unlock() })

	// Restore runs before add-ons load and caches the empty list.
	sel.Set(currentTurnStyle().label)
	if sel.Get() != "Classic" {
		t.Fatalf("before add-ons load select shows %q, want Classic", sel.Get())
	}

	stop := addonhost.TurnStylesChanged.Listen(func(struct{}) { refreshAddonTurnStyles() })
	t.Cleanup(stop)

	// Add-ons finish loading within the 2 s cache window, before any frame is drawn.
	h.mu.Lock()
	h.styles = []addonhost.TurnStyle{{ID: "glow", Name: "Glow"}}
	h.mu.Unlock()
	addonhost.TurnStylesChanged.Emit(struct{}{})
	if !slices.Contains(opts.Get(), "Glow") || sel.Get() != "Glow" || asked != 1 {
		t.Fatalf("after load: opts=%v value=%q reconnects=%d", opts.Get(), sel.Get(), asked)
	}

	// Removing the add-on drops the option and restores Classic on the select.
	h.mu.Lock()
	h.styles = nil
	h.mu.Unlock()
	addonhost.TurnStylesChanged.Emit(struct{}{})
	if slices.Contains(opts.Get(), "Glow") || sel.Get() != "Classic" || asked != 2 {
		t.Fatalf("after removal: opts=%v value=%q reconnects=%d", opts.Get(), sel.Get(), asked)
	}
}

// Multi-frame done/failed pack animations keep redrawing while lingering and quiet; a Once animation
// that has reached its last frame, or a single-frame phase, settles and stops.
func TestTurnPackSettled(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Pack.Phases = map[string]addonapi.TurnPhase{
		addonapi.TurnListening: {Frames: []string{"red"}, FPS: 1},
		addonapi.TurnDone:      {Frames: []string{"red", "green"}, FPS: 2, Once: true},
		addonapi.TurnFailed:    {Frames: []string{"red", "green"}, FPS: 2},
	}
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	v := addonTurnPack("addon:glow")
	t0 := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)
	ev := &eqView{style: "addon:glow", phase: "lingering", quiet: true}

	if turnPackSettled(ev, false, t0) {
		t.Error("Once done animation reported settled before its first frame")
	}
	turnPackFrames(v, addonapi.TurnDone, 0, false, t0)
	if turnPackSettled(ev, false, t0) {
		t.Error("Once done animation reported settled on its first frame")
	}
	t1 := t0.Add(600 * time.Millisecond)
	turnPackFrames(v, addonapi.TurnDone, 0, false, t1)
	if !turnPackSettled(ev, false, t1) {
		t.Error("Once done animation did not settle after its last frame")
	}

	// A looping failed animation stays active while lingering and quiet.
	turnPackFrames(v, addonapi.TurnFailed, 0, false, t1)
	if turnPackSettled(ev, true, t1.Add(5*time.Second)) {
		t.Error("looping failed animation reported settled")
	}

	// A single-frame phase and non-add-on styles settle at once.
	if !turnPackSettled(&eqView{style: "addon:glow", phase: "listening", quiet: true}, false, t0) {
		t.Error("single-frame phase did not settle")
	}
	if !turnPackSettled(&eqView{style: "equalizer", phase: "lingering", quiet: true}, false, t0) {
		t.Error("built-in style did not settle")
	}
}

// Ending a turn while still listening resets the phase timer so the next turn's Once listening
// animation plays from its first frame rather than jumping to its last.
func TestAddonTurnPhaseResetsBetweenTurns(t *testing.T) {
	h := useTurnHost(t, addonapi.TurnAbove)
	h.has = true
	h.frames.Pack.Phases[addonapi.TurnListening] = addonapi.TurnPhase{
		Frames: []string{"red", "green"}, FPS: 2, Once: true,
	}
	decodeTurnPack("glow")
	waitPack(t, "addon:glow", true)
	v := addonTurnPack("addon:glow")
	t0 := time.Date(2026, 12, 3, 20, 0, 0, 0, time.Local)

	d := &Display{poke: make(chan struct{}, 1), view: voice.State{Phase: "idle"}}
	d.changed(voice.State{Phase: "listening"})
	frames, _ := turnPackFrames(v, addonapi.TurnListening, 0, false, t0)
	if len(frames) != 1 || frames[0].RGBAAt(0, 0) != packRed {
		t.Fatalf("first turn frame 0 = %v, want red", frames)
	}
	frames, _ = turnPackFrames(v, addonapi.TurnListening, 0, false, t0.Add(600*time.Millisecond))
	if len(frames) != 1 || frames[0].RGBAAt(0, 0) != packGreen {
		t.Fatalf("first turn last frame = %v, want green", frames)
	}

	// Turn ends directly from listening, then a second turn opens ten seconds later.
	d.changed(voice.State{Phase: "idle"})
	d.changed(voice.State{Phase: "listening"})
	frames, _ = turnPackFrames(v, addonapi.TurnListening, 0, false, t0.Add(10*time.Second))
	if len(frames) != 1 || frames[0].RGBAAt(0, 0) != packRed {
		t.Fatalf("second turn frame 0 = %v, want red (stale since)", frames)
	}

	// Resetting when a turn ends (idle frame) also restarts the next turn from frame 0.
	turnPackFrames(v, addonapi.TurnListening, 0, false, t0.Add(11*time.Second))
	resetAddonTurnPhase()
	frames, _ = turnPackFrames(v, addonapi.TurnListening, 0, false, t0.Add(20*time.Second))
	if len(frames) != 1 || frames[0].RGBAAt(0, 0) != packRed {
		t.Fatalf("after idle reset frame 0 = %v, want red", frames)
	}
}
