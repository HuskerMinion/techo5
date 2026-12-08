package serve

import (
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// face.status needs the screen.face capability, and is unavailable on a device without a screen
// (a Dot).
func TestFaceNeedsCapability(t *testing.T) {
	r := newRig(t, func(dir string) Grant {
		g := everything(dir)
		g.Caps = []string{addonapi.CapScreen}
		return g
	})
	r.s.SetScreen(&sink{})
	c := r.dial()
	if _, err := c.FaceStatus(ctx(t)); code(err) != addonapi.CodeDenied {
		t.Fatalf("face.status without screen.face: %v", err)
	}

	rNoScreen := newRig(t, everything)
	cNoScreen := rNoScreen.dial()
	if _, err := cNoScreen.FaceStatus(ctx(t)); code(err) != addonapi.CodeUnavailable {
		t.Fatalf("face.status on a device without a screen: %v", err)
	}
}

// nextFaceEvent reads the next event of kind want from c before the test deadline.
func nextFaceEvent(t *testing.T, c *addonapi.Client, want string) addonapi.Event {
	t.Helper()
	select {
	case ev, ok := <-c.Events():
		if !ok {
			t.Fatalf("events closed waiting for %s", want)
		}
		if ev.Event != want {
			t.Fatalf("got event %q, want %q", ev.Event, want)
		}
		return ev
	case <-time.After(5 * time.Second):
		t.Fatalf("waited too long for %s event", want)
		return addonapi.Event{}
	}
}

// face.status answers the add-on's current face state, and face.state fires only when a field
// changes, carrying chosen, shown and reason through shown, preempted, night, off and unchosen.
func TestFaceStatusAndState(t *testing.T) {
	r, _, c := screenRig(t)

	got, err := c.FaceStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	want := addonapi.FaceStatus{Chosen: false, Shown: false, Reason: addonapi.FaceReasonUnchosen}
	if got != want {
		t.Fatalf("initial face.status = %+v, want %+v", got, want)
	}

	readState := func(want addonapi.FaceStatus) {
		t.Helper()
		ev := nextFaceEvent(t, c, addonapi.EventFaceState)
		var st addonapi.FaceStatus
		if err := ev.Decode(&st); err != nil {
			t.Fatalf("decoding face.state: %v", err)
		}
		if st != want {
			t.Fatalf("face.state = %+v, want %+v", st, want)
		}
		cur, err := c.FaceStatus(ctx(t))
		if err != nil {
			t.Fatal(err)
		}
		if cur != want {
			t.Fatalf("face.status = %+v, want %+v", cur, want)
		}
	}

	// Chosen and shown.
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	readState(addonapi.FaceStatus{Chosen: true, Shown: true, Reason: addonapi.FaceReasonShown})

	// Setting the same state again sends no duplicate event.
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)

	// Preempted, night, off, then unchosen (another add-on chosen).
	r.s.SetFaceState("meals", false, addonapi.FaceReasonPreempted)
	readState(addonapi.FaceStatus{Chosen: true, Shown: false, Reason: addonapi.FaceReasonPreempted})

	r.s.SetFaceState("meals", false, addonapi.FaceReasonNight)
	readState(addonapi.FaceStatus{Chosen: true, Shown: false, Reason: addonapi.FaceReasonNight})

	r.s.SetFaceState("meals", false, addonapi.FaceReasonOff)
	readState(addonapi.FaceStatus{Chosen: true, Shown: false, Reason: addonapi.FaceReasonOff})

	r.s.SetFaceState("other", true, addonapi.FaceReasonShown)
	readState(addonapi.FaceStatus{Chosen: false, Shown: false, Reason: addonapi.FaceReasonUnchosen})

	// An add-on opened after it was already chosen inherits the current face state immediately.
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	c2 := r.dial()
	if cur, err := c2.FaceStatus(ctx(t)); err != nil || !cur.Chosen || !cur.Shown || cur.Reason != addonapi.FaceReasonShown {
		t.Fatalf("reconnected face.status = %+v, err = %v", cur, err)
	}
}

// While shown as a home face, scene.patch on page is held to one a second: rapid patches are
// merged and applied on the next second (never refused), Touch/Change/Swipe reach the face,
// scene.set supersedes buffered patches immediately, and leaving shown flushes pending patches.
func TestFacePatchMergedAndTouch(t *testing.T) {
	oldEvery := facePatchEvery
	facePatchEvery = 80 * time.Millisecond
	t.Cleanup(func() { facePatchEvery = oldEvery })

	r, _, c := screenRig(t)
	root := addonapi.Column(
		addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a0"},
		addonapi.Block{Type: addonapi.BlockText, ID: "b", Text: "b0"},
		addonapi.Button("play", "Play", ""),
	)
	if err := c.SetScene(ctx(t), addonapi.OnPage, root); err != nil {
		t.Fatal(err)
	}
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	_ = nextFaceEvent(t, c, addonapi.EventFaceState)

	// Touch and Swipe reach the add-on while shown as a face, without pageShown being set.
	if !touch(r, "meals", addonapi.OnPage, "play") {
		t.Fatal("touch on shown home face was not delivered")
	}
	if ev := nextFaceEvent(t, c, addonapi.EventTouch); ev.Event != addonapi.EventTouch {
		t.Fatalf("expected touch event, got %+v", ev)
	}
	if !r.s.Swipe("meals", addonapi.SwipeLeft) {
		t.Fatal("swipe on shown home face was not delivered")
	}
	if ev := nextFaceEvent(t, c, addonapi.EventSwipe); ev.Event != addonapi.EventSwipe {
		t.Fatalf("expected swipe event, got %+v", ev)
	}

	// First patch commits immediately.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a1"}); err != nil {
		t.Fatal(err)
	}
	sc, _ := r.s.Scene("meals", addonapi.OnPage)
	if b, _ := sc.Root.Find("a"); b.Text != "a1" {
		t.Fatalf("first face patch not committed immediately: a=%q", b.Text)
	}
	rev1 := sc.Rev

	// Two rapid patches within facePatchEvery succeed (not refused) and are buffered + merged.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a2"}); err != nil {
		t.Fatalf("second rapid patch refused: %v", err)
	}
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "b", addonapi.Block{Type: addonapi.BlockText, ID: "b", Text: "b2"}); err != nil {
		t.Fatalf("third rapid patch refused: %v", err)
	}
	scNow, _ := r.s.Scene("meals", addonapi.OnPage)
	if scNow.Rev != rev1 {
		t.Fatalf("rapid face patches committed immediately (rev %d -> %d)", rev1, scNow.Rev)
	}

	// Once facePatchEvery elapses, both patches land together in one revision.
	eventually(t, "merged face patches to commit", func() bool {
		sc, ok := r.s.Scene("meals", addonapi.OnPage)
		if !ok {
			return false
		}
		a, _ := sc.Root.Find("a")
		b, _ := sc.Root.Find("b")
		return a.Text == "a2" && b.Text == "b2" && sc.Rev == rev1+1
	})

	// A rapid patch buffered when leaving shown is flushed immediately instead of waiting.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a3"}); err != nil {
		t.Fatal(err)
	}
	r.s.SetFaceState("meals", false, addonapi.FaceReasonPreempted)
	scAfter, _ := r.s.Scene("meals", addonapi.OnPage)
	if a, _ := scAfter.Root.Find("a"); a.Text != "a3" {
		t.Fatalf("buffered face patch not flushed on leaving shown: a=%q", a.Text)
	}
}
