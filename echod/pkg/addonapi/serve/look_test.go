package serve

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type spotFakeDevice struct{ *fakeDevice }

func (d spotFakeDevice) Info() addonapi.Device {
	return addonapi.Device{Family: "spot", Board: "rook", Width: 480, Height: 480, Language: "en"}
}

func sampleCanvas() addonapi.Block {
	return addonapi.Canvas("bg", "saira",
		addonapi.CanvasSlot("station", 0.10, 0.22, 0.80, 0.14, addonapi.Title("KXYZ 101.1"), "#f5e6c8"),
		addonapi.CanvasSlot("play", 0.40, 0.64, 0.20, 0.18, addonapi.Button("play", "Play", "")),
	)
}

// A canvas root block is refused on an ordinary screen-only page and on a card, with bad_request,
// and accepted on a face (screen.face) or a full-screen page (screen.full).
func TestCanvasCapabilityAndSurface(t *testing.T) {
	// Ordinary page (screen only, neither screen.face nor screen.full): refused with bad_request.
	rPlain := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen}
		return g
	})
	rPlain.s.SetScreen(&sink{})
	cPlain := rPlain.dial()
	if err := cPlain.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas on plain page: want bad_request, got %v", err)
	}

	// Face add-on without "looks": true in addon.json is refused with bad_request.
	rNoLooksFace := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen, addonapi.CapScreenFace}
		g.Looks = false
		return g
	})
	rNoLooksFace.s.SetScreen(&sink{})
	cNoLooksFace := rNoLooksFace.dial()
	if err := cNoLooksFace.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas on face without looks=true: want bad_request, got %v", err)
	}

	// Full-screen add-on without "looks": true in addon.json is refused with bad_request.
	rNoLooksFull := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen, addonapi.CapScreenFull}
		g.Looks = false
		return g
	})
	rNoLooksFull.s.SetScreen(&sink{})
	cNoLooksFull := rNoLooksFull.dial()
	if err := cNoLooksFull.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas on full page without looks=true: want bad_request, got %v", err)
	}

	// Face add-on (screen.face) with looks=true: accepted on page, refused on card.
	rFace := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen, addonapi.CapScreenFace}
		g.FaceTime = true
		g.Looks = true
		return g
	})
	rFace.s.SetScreen(&sink{})
	cFace := rFace.dial()
	if err := cFace.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); err != nil {
		t.Fatalf("canvas on face page: %v", err)
	}
	// Send raw scene.set on card (bypassing Client.SetScene's client-side check) to verify server refusal too.
	if err := cFace.Call(ctx(t), addonapi.OpSceneSet, addonapi.SceneSet{On: addonapi.OnCard, Scene: sampleCanvas()}, nil); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas on card: want bad_request, got %v", err)
	}

	// Overlap with face's small time (top-left on Show) refused because FaceTime is true.
	overTime := addonapi.Canvas("bg", "",
		addonapi.CanvasSlot("bad_time", 0.02, 0.04, 0.15, 0.10, addonapi.Title("Overlap"), "#ffffff"),
	)
	if err := cFace.SetScene(ctx(t), addonapi.OnPage, overTime); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas overlapping face small time: want bad_request, got %v", err)
	}

	// Overlap with Show's top-center status pill refused.
	overPill := addonapi.Canvas("bg", "",
		addonapi.CanvasSlot("bad_pill", 0.40, 0.01, 0.20, 0.10, addonapi.Title("Pill"), "#ffffff"),
	)
	if err := cFace.SetScene(ctx(t), addonapi.OnPage, overPill); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas overlapping status pill: want bad_request, got %v", err)
	}

	// Full-screen page (screen.full): accepted when clear of top-right pill/close, refused over it.
	rFull := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen, addonapi.CapScreenFull}
		return g
	})
	rFull.s.SetScreen(&sink{})
	cFull := rFull.dial()
	if err := cFull.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); err != nil {
		t.Fatalf("canvas on screen.full page: %v", err)
	}
	overClose := addonapi.Canvas("bg", "",
		addonapi.CanvasSlot("bad_close", 0.85, 0.02, 0.12, 0.10, addonapi.Title("X"), "#ffffff"),
	)
	if err := cFull.SetScene(ctx(t), addonapi.OnPage, overClose); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("canvas overlapping full-page close: want bad_request, got %v", err)
	}
}

// On the Spot, slots outside the 480x480 circle are refused with bad_request at scene.set.
func TestCanvasSpotCircleRefusal(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen, addonapi.CapScreenFace}
		return g
	})
	r.s.Device = spotFakeDevice{r.d}
	r.s.SetScreen(&sink{})
	c := r.dial()

	outside := addonapi.Canvas("bg", "",
		addonapi.CanvasSlot("corner", 0.02, 0.02, 0.20, 0.15, addonapi.Title("Corner"), "#ffffff"),
	)
	if err := c.SetScene(ctx(t), addonapi.OnPage, outside); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("spot corner slot: want bad_request, got %v", err)
	}

	inside := addonapi.Canvas("bg", "",
		addonapi.CanvasSlot("center", 0.20, 0.25, 0.60, 0.16, addonapi.Title("Center"), "#ffffff"),
	)
	if err := c.SetScene(ctx(t), addonapi.OnPage, inside); err != nil {
		t.Fatalf("spot inside-circle slot: %v", err)
	}
}

// scene.patch replaces a canvas slot's block by slot id, keeping the slot's box and color, refuses
// invalid replacements, and keeps taps working on patched controls.
func TestCanvasPatchBySlotID(t *testing.T) {
	r, _, c := screenRig(t)
	if err := c.SetScene(ctx(t), addonapi.OnPage, sampleCanvas()); err != nil {
		t.Fatal(err)
	}

	// Patch text slot by its slot id.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "station", addonapi.Title("WABC 770")); err != nil {
		t.Fatalf("patch station slot: %v", err)
	}
	sc, ok := r.s.Scene("meals", addonapi.OnPage)
	if !ok {
		t.Fatal("missing page scene")
	}
	if sc.Root.Slots[0].Block.Text != "WABC 770" || sc.Root.Slots[0].Color != "#f5e6c8" {
		t.Fatalf("patched slot = %+v", sc.Root.Slots[0])
	}

	// Patch button slot by its slot id.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "play", addonapi.Button("play", "Pause", "")); err != nil {
		t.Fatalf("patch play slot: %v", err)
	}
	sc, _ = r.s.Scene("meals", addonapi.OnPage)
	if sc.Root.Slots[1].Block.Label != "Pause" {
		t.Fatalf("patched button label = %q, want Pause", sc.Root.Slots[1].Block.Label)
	}

	// A tap on the patched button reaches the add-on when the face is shown.
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	_ = nextFaceEvent(t, c, addonapi.EventFaceState)
	if !touch(r, "meals", addonapi.OnPage, "play") {
		t.Fatal("touch on canvas button slot was not delivered")
	}
	if ev := nextFaceEvent(t, c, addonapi.EventTouch); ev.Event != addonapi.EventTouch {
		t.Fatalf("expected touch event, got %+v", ev)
	}

	// Patching a slot with a disallowed block type (column) is refused with bad_request.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "play", addonapi.Column(addonapi.Text("bad"))); code(err) != addonapi.CodeBadRequest {
		t.Fatalf("patch slot with column: want bad_request, got %v", err)
	}
}
