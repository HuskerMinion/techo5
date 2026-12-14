package detect

import (
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

type fakeVendor struct {
	fed       atomic.Int64
	heard     atomic.Bool
	heardStop atomic.Bool
	why       atomic.Pointer[string]
	stopped   atomic.Bool
	notUp     atomic.Bool
	done      chan struct{}
}

func (f *fakeVendor) Ready() bool { return !f.notUp.Load() }
func (f *fakeVendor) Done() <-chan struct{} {
	if f.done == nil {
		return nil
	}
	return f.done
}

func (f *fakeVendor) Feed([]int16)                  { f.fed.Add(1) }
func (f *fakeVendor) Heard() bool                   { return f.heard.Swap(false) }
func (f *fakeVendor) HeardStop() bool               { return f.heardStop.Swap(false) }
func (f *fakeVendor) Stop()                         { f.stopped.Store(true) }
func (f *fakeVendor) StopWithin(time.Duration) bool { f.stopped.Store(true); return true }
func (f *fakeVendor) Failed() (string, bool) {
	if p := f.why.Load(); p != nil {
		return *p, true
	}
	return "", false
}

func useFakeVendor(t *testing.T) *fakeVendor {
	fv := &fakeVendor{}
	was := startVendor
	startVendor = func(wake.Model, <-chan struct{}) vendorRunner { return fv }
	t.Cleanup(func() { startVendor = was })
	return fv
}

// An acceptance from the unit's own Amazon engine fires the slot once through the normal engine path,
// with nothing in between counted as a near miss; feeding goes on every frame.
func TestVendorWordFiresThroughEngine(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	e.Threshold = func(int) float64 { return 0.97 }
	frame := make([]int16, mic.FrameSamples)
	for i := 0; i < 5; i++ {
		e.score(frame, e.source)
	}
	if p, _ := e.Detection(0); p != 0 {
		t.Fatalf("fired with nothing heard: %v", p)
	}
	fv.heard.Store(true)
	e.score(frame, e.source)
	if p, c := e.Detection(0); p != 1 || c != 0.97 {
		t.Fatalf("Detection = (%v, %v), want (1, 0.97)", p, c)
	}
	if fv.fed.Load() != 6 {
		t.Errorf("fed %d frames, want 6", fv.fed.Load())
	}
}

// An engine that was given up on (no Fire OS engine, or crashing) leaves its slot, and is stopped.
func TestVendorWordFailureClearsSlot(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(1, wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	why := "this unit's Fire OS has no Amazon wake engine"
	fv.why.Store(&why)
	e.score(make([]int16, mic.FrameSamples), e.source)
	if e.slots[1].loaded {
		t.Fatal("slot still holds a failed vendor word")
	}
	for end := time.Now().Add(3 * time.Second); !fv.stopped.Load() && time.Now().Before(end); {
		time.Sleep(5 * time.Millisecond) // Stop runs off the audio path
	}
	if !fv.stopped.Load() {
		t.Error("failed engine not stopped")
	}
}

// The vendor engine's id carries the reserved prefix, so nothing uploaded can take it.
func TestVendorWordIDIsReserved(t *testing.T) {
	if m := vendorWord(); !strings.HasPrefix(m.ID, wake.VendorPrefix) || m.Kind != wake.KindVendor {
		t.Fatalf("vendorWord = %+v", m)
	}
}

// A word whose engine is not up yet gets no score at all, so the slot is not counted ready.
func TestVendorWordNotScoredUntilReady(t *testing.T) {
	fv := useFakeVendor(t)
	fv.notUp.Store(true)
	b := newVendorBackend()
	_ = b.load(wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor})
	if scores, _ := b.feed(make([]int16, 160)); len(scores) != 0 {
		t.Fatalf("scored before ready: %v", scores)
	}
	fv.notUp.Store(false)
	if scores, _ := b.feed(make([]int16, 160)); scores["vendor_alexa"] != 0 || len(scores) != 1 {
		t.Fatalf("after ready: %v", scores)
	}
}

// The word chosen again starts its engine after the last one has ended.
func TestVendorWordChosenAgainWaitsForTheLast(t *testing.T) {
	first := &fakeVendor{done: make(chan struct{})}
	var got <-chan struct{}
	calls := 0
	was := startVendor
	startVendor = func(_ wake.Model, after <-chan struct{}) vendorRunner {
		calls++
		if calls == 1 {
			return first
		}
		got = after
		return &fakeVendor{}
	}
	t.Cleanup(func() { startVendor = was })
	b := newVendorBackend()
	m := wake.Model{ID: "vendor_alexa", Kind: wake.KindVendor}
	_ = b.load(m)
	b.unload(m.ID)
	_ = b.load(m)
	if got == nil || got != (<-chan struct{})(first.done) {
		t.Fatal("the second engine was not told to wait for the first")
	}
}

// A backend built while another still closes (a word chosen right after a mute) starts its engine only
// after the old one has ended: the stop chain is kept outside the backend (release review).
func TestANewVendorBackendWaitsForOneStillClosing(t *testing.T) {
	old := &fakeVendor{done: make(chan struct{})}
	var got []<-chan struct{}
	was := startVendor
	n := 0
	startVendor = func(_ wake.Model, after <-chan struct{}) vendorRunner {
		got = append(got, after)
		n++
		if n == 1 {
			return old
		}
		return &fakeVendor{}
	}
	t.Cleanup(func() { startVendor = was; takeVendorStop(vendorWord().ID) })

	a := newVendorBackend()
	_ = a.load(vendorWord())
	a.close() // its runner is told to stop; old.done is still open
	b := newVendorBackend()
	_ = b.load(vendorWord())
	if len(got) != 2 || got[1] == nil || got[1] != old.Done() {
		t.Fatalf("the new engine does not wait for the closing one: %v", got)
	}
	close(old.done)
}

// A follow-up STOP from the vendor engine is routed through Engine.OnVendorStop rather than as a
// second wake crossing, and waits one frame behind a concurrent Heard so OnDetect runs first.
func TestVendorWordStopRoutesThroughEngine(t *testing.T) {
	fv := useFakeVendor(t)
	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "vendor_alexa", Phrase: "Alexa (Amazon's engine)", Kind: wake.KindVendor}); err != nil {
		t.Fatal(err)
	}
	e.Threshold = func(int) float64 { return 0.9 }

	stops := make(chan string, 2)
	e.OnVendorStop = func(id string) { stops <- id }

	frame := make([]int16, mic.FrameSamples)
	fv.heard.Store(true)
	fv.heardStop.Store(true)
	e.score(frame, e.source)
	if p, _ := e.Detection(0); p != 1 {
		t.Fatalf("Detection after Heard = %v, want 1", p)
	}
	select {
	case id := <-stops:
		t.Fatalf("OnVendorStop(%q) fired on the same frame as Heard", id)
	case <-time.After(30 * time.Millisecond):
	}

	e.score(frame, e.source)
	select {
	case id := <-stops:
		if id != "vendor_alexa" {
			t.Fatalf("OnVendorStop id = %q, want vendor_alexa", id)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("OnVendorStop did not fire on the frame after Heard")
	}
}
