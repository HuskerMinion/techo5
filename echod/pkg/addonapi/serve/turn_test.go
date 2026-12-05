package serve

import (
	"sync"
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// turnSink counts what the display was told.
type turnSink struct {
	mu      sync.Mutex
	changed map[string]int
}

func (k *turnSink) TurnChanged(id string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.changed == nil {
		k.changed = map[string]int{}
	}
	k.changed[id]++
}

func (k *turnSink) count(id string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.changed[id]
}

var orbPack = addonapi.TurnPack{Place: addonapi.TurnAbove, Phases: map[string]addonapi.TurnPhase{
	addonapi.TurnListening: {Frames: []string{"a", "b"}, FPS: 10, Loud: []string{"q", "l"}},
	addonapi.TurnThinking:  {Frames: []string{"b"}, FPS: 1},
}}

// A pack names frames the add-on put; the display reads it with their bytes, and is told when it comes
// and when it goes with the add-on's last connection.
func TestTurnPack(t *testing.T) {
	r := newRig(t, everything)
	k := &turnSink{}
	r.s.SetTurn(k)
	c := r.dial()

	if err := c.SetTurnPack(ctx(t), orbPack); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("a pack naming frames never put: %v", err)
	}
	for _, n := range []string{"a", "b", "q", "l"} {
		if _, err := c.PutTurnFrame(ctx(t), n, pngBytes(t, 200, 200)); err != nil {
			t.Fatal(n, err)
		}
	}
	if k.count("meals") != 0 {
		t.Error("frames with no pack told the display")
	}
	if err := c.SetTurnPack(ctx(t), orbPack); err != nil {
		t.Fatal(err)
	}
	if k.count("meals") != 1 {
		t.Errorf("the display was told %d times of the pack", k.count("meals"))
	}
	got, ok := r.s.TurnPack("meals")
	if !ok || len(got.Frames) != 4 || got.Pack.Place != addonapi.TurnAbove {
		t.Fatalf("the pack as the display reads it: %v %+v", ok, got)
	}
	if ph := got.Pack.Phase(addonapi.TurnFailed); len(ph.Frames) != 2 {
		t.Errorf("failed borrows done, replying, then listening: %+v", ph)
	}
	if used := r.s.TurnUsed("meals"); used != 4*200*200*4 {
		t.Errorf("frames take %d", used)
	}

	// A frame the pack shows put again: the display decodes again.
	if _, err := c.PutTurnFrame(ctx(t), "a", pngBytes(t, 100, 100)); err != nil {
		t.Fatal(err)
	}
	if k.count("meals") != 2 {
		t.Error("a frame of the pack put again did not tell the display")
	}

	c.Close()
	eventually(t, "the pack goes with the last connection", func() bool {
		_, ok := r.s.TurnPack("meals")
		return !ok && k.count("meals") == 3
	})
}

// turn.clear lets the pack and frames go.
func TestTurnClear(t *testing.T) {
	r := newRig(t, everything)
	k := &turnSink{}
	r.s.SetTurn(k)
	c := r.dial()
	for _, n := range []string{"a", "b", "q", "l"} {
		if _, err := c.PutTurnFrame(ctx(t), n, pngBytes(t, 50, 50)); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.SetTurnPack(ctx(t), orbPack); err != nil {
		t.Fatal(err)
	}
	if err := c.ClearTurnPack(ctx(t)); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.s.TurnPack("meals"); ok || r.s.TurnUsed("meals") != 0 {
		t.Error("turn.clear kept the pack or its frames")
	}
}

// Frames are held to their size, their count and the budget.
func TestTurnFrameLimits(t *testing.T) {
	r := newRig(t, everything)
	r.s.SetTurn(&turnSink{})
	c := r.dial()
	if _, err := c.PutTurnFrame(ctx(t), "big", pngBytes(t, addonapi.MaxTurnFrameSide+1, 10)); code(err) != addonapi.CodeTooLarge {
		t.Errorf("a frame past the side: %v", err)
	}
	// 600×600 is 1.44 MB counted; the ninth passes 12 MB.
	for i := range 8 {
		if _, err := c.PutTurnFrame(ctx(t), "f"+string(rune('a'+i)), pngBytes(t, 600, 600)); err != nil {
			t.Fatal(i, err)
		}
	}
	if _, err := c.PutTurnFrame(ctx(t), "fz", pngBytes(t, 600, 600)); code(err) != addonapi.CodeTooLarge {
		t.Errorf("a frame past the budget: %v", err)
	}
	// Put again in its place, a frame is counted once.
	if _, err := c.PutTurnFrame(ctx(t), "fa", pngBytes(t, 600, 600)); err != nil {
		t.Errorf("a frame put again in its own place: %v", err)
	}
}

// Without the capability, or on a device with no turn screen, the ops are refused.
func TestTurnRefused(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapCommands}
		return g
	})
	r.s.SetTurn(&turnSink{})
	c := r.dial()
	if _, err := c.PutTurnFrame(ctx(t), "a", pngBytes(t, 10, 10)); code(err) != addonapi.CodeDenied {
		t.Errorf("a frame without turn.style: %v", err)
	}

	r2 := newRig(t, everything)
	c2 := r2.dial()
	if _, err := c2.PutTurnFrame(ctx(t), "a", pngBytes(t, 10, 10)); code(err) != addonapi.CodeUnavailable {
		t.Errorf("a frame on a device with no turn screen: %v", err)
	}
}

// On a device with no screen, frames are checked and let go, and a pack naming them is taken for its
// ring look.
func TestTurnNoScreen(t *testing.T) {
	r := newRig(t, everything)
	r.s.NoTurnScreen = true
	k := &turnSink{}
	r.s.SetTurn(k)
	c := r.dial()
	if _, err := c.PutTurnFrame(ctx(t), "a", pngBytes(t, 50, 50)); err != nil {
		t.Fatal(err)
	}
	if r.s.TurnUsed("meals") != 0 {
		t.Error("a frame was kept on a device with no screen")
	}
	ring := []string{"ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000", "ff0000"}
	p := orbPack
	p.Ring = map[string]addonapi.TurnRing{addonapi.TurnListening: {Frames: [][]string{ring}, FPS: 1}}
	if err := c.SetTurnPack(ctx(t), p); err != nil {
		t.Fatal(err)
	}
	got, ok := r.s.TurnPack("meals")
	if !ok || len(got.Pack.Ring) != 1 || len(got.Frames) != 0 {
		t.Errorf("the pack on a device with no screen: %v %+v", ok, got)
	}
}

// turn2 fields (heading, words, font, pack fps and per-phase fps override) pass through SetTurnPack
// to TurnPack intact, and invalid turn2 fields are refused.
func TestTurnPackTurn2(t *testing.T) {
	r := newRig(t, everything)
	k := &turnSink{}
	r.s.SetTurn(k)
	c := r.dial()
	for _, n := range []string{"a", "b"} {
		if _, err := c.PutTurnFrame(ctx(t), n, pngBytes(t, 60, 60)); err != nil {
			t.Fatal(n, err)
		}
	}
	pack := addonapi.TurnPack{
		Place: addonapi.TurnBeside,
		FPS:   6,
		Font:  "Orbitron",
		Heading: &addonapi.TurnHeading{
			Position: addonapi.TurnHeadingBelow,
			Phases: map[string]addonapi.TurnHeadingPhase{
				addonapi.TurnListening: {PhaseName: true},
				addonapi.TurnThinking:  {Text: "Working"},
				addonapi.TurnReplying:  {Text: "Answer"},
			},
		},
		Words: &addonapi.TurnWords{
			HeardColor:    "#99aabb",
			ReplyColor:    "#69f0ae",
			Weight:        addonapi.TurnWeightBold,
			LetterSpacing: 4,
			Align:         addonapi.TurnAlignBottom,
		},
		Phases: map[string]addonapi.TurnPhase{
			addonapi.TurnListening: {Frames: []string{"a"}},
			addonapi.TurnThinking:  {Frames: []string{"b"}, FPS: 15},
		},
	}
	if err := c.SetTurnPack(ctx(t), pack); err != nil {
		t.Fatalf("valid turn2 pack refused: %v", err)
	}
	got, ok := r.s.TurnPack("meals")
	if !ok {
		t.Fatal("pack missing after SetTurnPack")
	}
	if got.Pack.FPS != 6 || got.Pack.PhaseFPS(addonapi.TurnListening) != 6 || got.Pack.PhaseFPS(addonapi.TurnThinking) != 15 {
		t.Errorf("fps = %d, listening = %d, thinking = %d", got.Pack.FPS, got.Pack.PhaseFPS(addonapi.TurnListening), got.Pack.PhaseFPS(addonapi.TurnThinking))
	}
	if got.Pack.Font != "Orbitron" {
		t.Errorf("font = %q, want Orbitron", got.Pack.Font)
	}
	if got.Pack.Heading == nil || got.Pack.Heading.Position != addonapi.TurnHeadingBelow ||
		!got.Pack.Heading.Phases[addonapi.TurnListening].PhaseName ||
		got.Pack.Heading.Phases[addonapi.TurnThinking].Text != "Working" {
		t.Errorf("heading = %+v", got.Pack.Heading)
	}
	if got.Pack.Words == nil || got.Pack.Words.HeardColor != "#99aabb" || got.Pack.Words.ReplyColor != "#69f0ae" ||
		got.Pack.Words.Weight != addonapi.TurnWeightBold || got.Pack.Words.LetterSpacing != 4 ||
		got.Pack.Words.Align != addonapi.TurnAlignBottom {
		t.Errorf("words = %+v", got.Pack.Words)
	}

	// Picture-only words "none" also carries through.
	picOnly := addonapi.TurnPack{
		Place:  addonapi.TurnAbove,
		FPS:    3,
		Words:  &addonapi.TurnWords{None: true},
		Phases: map[string]addonapi.TurnPhase{addonapi.TurnListening: {Frames: []string{"a"}}},
	}
	if err := c.SetTurnPack(ctx(t), picOnly); err != nil {
		t.Fatalf("words none pack refused: %v", err)
	}
	got, ok = r.s.TurnPack("meals")
	if !ok || !got.Pack.WordsNone() {
		t.Fatalf("words none lost: ok=%v words=%+v", ok, got.Pack.Words)
	}

	// An invalid turn2 field is refused and leaves the previous pack in place.
	bad := pack
	bad.Words = &addonapi.TurnWords{ReplyColor: "notacolor"}
	if err := c.SetTurnPack(ctx(t), bad); code(err) != addonapi.CodeBadRequest {
		t.Errorf("bad reply_color: %v", err)
	}
	got, ok = r.s.TurnPack("meals")
	if !ok || !got.Pack.WordsNone() {
		t.Errorf("refused pack replaced the prior pack: ok=%v words=%+v", ok, got.Pack.Words)
	}
}
