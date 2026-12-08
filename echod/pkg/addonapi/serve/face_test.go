package serve

import (
	"fmt"
	"sync"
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

// A patch arriving after SetFaceState(Shown=false) flips status but before flushFacePatch takes
// a.sceneMu folds the pending patch's ids, clears the pending patch and timer, and is not
// overwritten by the later flush; and a stale timer generation does not flush a newer batch early.
func TestFacePatchLeaveRaceAndStaleTimer(t *testing.T) {
	oldEvery := facePatchEvery
	facePatchEvery = 10 * time.Second
	t.Cleanup(func() { facePatchEvery = oldEvery })

	r, _, c := screenRig(t)
	r.freeze()
	// The rig's hello ran on the real clock: move the frozen one past it, so the rate limit's
	// window does not see this test's requests as made before those.
	r.advance(time.Since(r.s.Now()) + time.Hour)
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

	// First patch commits immediately; second patch is buffered with a timer.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a1"}); err != nil {
		t.Fatal(err)
	}
	r.advance(time.Millisecond)
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a2"}); err != nil {
		t.Fatal(err)
	}

	r.s.mu.Lock()
	a := r.s.addons["meals"]
	oldGen := a.screen.facePatchGen
	// Simulate the window after SetFaceState flipped Shown=false and released s.mu, before
	// flushFacePatch acquires a.sceneMu: a newer patch ("b") arrives and commits via !Shown.
	a.face.status.Shown = false
	r.s.mu.Unlock()

	if err := c.PatchScene(ctx(t), addonapi.OnPage, "b", addonapi.Block{Type: addonapi.BlockText, ID: "b", Text: "b2"}); err != nil {
		t.Fatal(err)
	}
	// Now the racing flushFacePatch runs and must NOT overwrite the newer patch.
	r.s.flushFacePatch(a)
	sc, _ := r.s.Scene("meals", addonapi.OnPage)
	if av, _ := sc.Root.Find("a"); av.Text != "a2" {
		t.Fatalf("after racing flush, a = %q, want a2", av.Text)
	}
	if bv, _ := sc.Root.Find("b"); bv.Text != "b2" {
		t.Fatalf("after racing flush, b = %q, want b2 (newer patch was lost)", bv.Text)
	}

	// Re-enter shown and buffer a new batch; firing the stale oldGen timer must not flush it early.
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	_ = nextFaceEvent(t, c, addonapi.EventFaceState)
	r.advance(time.Millisecond)
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "a", addonapi.Block{Type: addonapi.BlockText, ID: "a", Text: "a3"}); err != nil {
		t.Fatal(err)
	}
	revBefore := sc.Rev
	r.s.flushFacePatchGen(a, oldGen)
	scStill, _ := r.s.Scene("meals", addonapi.OnPage)
	if scStill.Rev != revBefore {
		t.Fatalf("stale timer generation flushed newer batch early: rev %d -> %d", revBefore, scStill.Rev)
	}
}

// Concurrent SetFaceState calls emit face.state events in serialized order matching the final
// face.status.
func TestSetFaceStateSerializedOrder(t *testing.T) {
	r, _, c := screenRig(t)
	var wg sync.WaitGroup
	for i := range 20 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if i%2 == 0 {
				r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
			} else {
				r.s.SetFaceState("meals", false, addonapi.FaceReasonPreempted)
			}
		}(i)
	}
	wg.Wait()
	// Set a final distinct state (night) and verify the last face.state event matches face.status.
	r.s.SetFaceState("meals", false, addonapi.FaceReasonNight)
	want := addonapi.FaceStatus{Chosen: true, Shown: false, Reason: addonapi.FaceReasonNight}
	var last addonapi.FaceStatus
	deadline := time.After(5 * time.Second)
	for last != want {
		select {
		case ev := <-c.Events():
			if ev.Event != addonapi.EventFaceState {
				continue
			}
			if err := ev.Decode(&last); err != nil {
				t.Fatal(err)
			}
		case <-deadline:
			t.Fatalf("last face.state = %+v, never reached %+v", last, want)
		}
	}
	got, err := c.FaceStatus(ctx(t))
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("face.status = %+v, want %+v", got, want)
	}
}

// Buffered face patches deduplicate repeated block ids and fall back to resetting tap revisions for
// the whole scene once more than maxFacePatchIDs distinct ids pile up inside one coalescing window.
func TestFacePatchIDsDeduplicatedAndCapped(t *testing.T) {
	oldEvery := facePatchEvery
	facePatchEvery = 10 * time.Second
	t.Cleanup(func() { facePatchEvery = oldEvery })

	r, _, c := screenRig(t)
	r.freeze()
	r.advance(time.Since(r.s.Now()) + time.Hour)

	const total = maxFacePatchIDs + 10
	children := make([]addonapi.Block, 0, total+1)
	for i := range total {
		id := fmt.Sprintf("t%d", i)
		children = append(children, addonapi.Block{Type: addonapi.BlockText, ID: id, Text: "v0"})
	}
	children = append(children, addonapi.Button("untouched", "Go", ""))
	if err := c.SetScene(ctx(t), addonapi.OnPage, addonapi.Column(children...)); err != nil {
		t.Fatal(err)
	}
	r.s.SetFaceState("meals", true, addonapi.FaceReasonShown)
	_ = nextFaceEvent(t, c, addonapi.EventFaceState)

	// First patch commits immediately; subsequent patches inside facePatchEvery buffer.
	if err := c.PatchScene(ctx(t), addonapi.OnPage, "t0", addonapi.Block{Type: addonapi.BlockText, ID: "t0", Text: "v1"}); err != nil {
		t.Fatal(err)
	}
	scBefore, _ := r.s.Scene("meals", addonapi.OnPage)
	oldRev := scBefore.Rev

	// Patching the same id repeatedly keeps only one entry in facePatchIDs.
	r.advance(time.Millisecond)
	for i := range 20 {
		if err := c.PatchScene(ctx(t), addonapi.OnPage, "t0", addonapi.Block{Type: addonapi.BlockText, ID: "t0", Text: fmt.Sprintf("r%d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	r.s.mu.Lock()
	a := r.s.addons["meals"]
	dedupLen := len(a.screen.facePatchIDs)
	allBefore := a.screen.facePatchAll
	r.s.mu.Unlock()
	if dedupLen != 1 || allBefore {
		t.Fatalf("after 20 patches to same id: len(facePatchIDs)=%d facePatchAll=%v, want 1, false", dedupLen, allBefore)
	}

	// Patching more than maxFacePatchIDs distinct ids trips facePatchAll and drops the id slice.
	for i := 1; i <= maxFacePatchIDs+2; i++ {
		id := fmt.Sprintf("t%d", i)
		// Refill the connection's request bucket without crossing facePatchEvery (10 s).
		if i%15 == 1 {
			r.advance(time.Second)
		}
		if err := c.PatchScene(ctx(t), addonapi.OnPage, id, addonapi.Block{Type: addonapi.BlockText, ID: id, Text: "v2"}); err != nil {
			t.Fatalf("patch %s: %v", id, err)
		}
	}
	r.s.mu.Lock()
	cappedAll := a.screen.facePatchAll
	cappedLen := len(a.screen.facePatchIDs)
	r.s.mu.Unlock()
	if !cappedAll || cappedLen != 0 {
		t.Fatalf("past cap: facePatchAll=%v len(facePatchIDs)=%d, want true, 0", cappedAll, cappedLen)
	}

	// Flushing commits with whole-scene tap reset, so a stale tap from oldRev on an untouched
	// button is rejected.
	r.s.flushFacePatch(a)
	if r.s.Touch("meals", addonapi.OnPage, "untouched", oldRev) {
		t.Error("stale tap from before whole-scene face patch flush was accepted")
	}
}
