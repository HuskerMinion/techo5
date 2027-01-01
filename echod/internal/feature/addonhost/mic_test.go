package addonhost

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons/catalog"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

func micTestFrame(seed int16) []int16 {
	f := make([]int16, addonapi.MicFrameSamples)
	for i := range f {
		f[i] = seed + int16(i)
	}
	return f
}

// End-to-end host mic1 test:
// - tapping only starts on mic.start and stops on mic.stop / mute / close
// - speaker-playing and voice-turn flags reach mic.sock accurately
// - mute and privacy.Hush (SoftwareCut) block all frames without sending zeroed frames
// - diagnostic HA entities "Add-on listening" and "Add-on listening names" track active listeners
// - MicListeningChanged fires on transitions
func TestHostMicTapMuteAndSensors(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newHostRig(t)
	r.g = addons.APIGrant{
		ID:   "soundai",
		Name: "Sound AI",
		UID:  uint32(os.Getuid()),
		Man: catalog.Manifest{
			ID: "soundai", Version: "0.1.0", Command: []string{"soundai"}, MemoryMB: 40, API: 1,
			Capabilities: []string{addonapi.CapMicListen},
		},
		Agreed:   catalog.Asks{Capabilities: []string{addonapi.CapMicListen}},
		Requires: []string{addonapi.LevelAPI1, addonapi.LevelMic1},
		BinDir:   filepath.Join(r.root, "meals", "bin"),
	}
	r.h.names = func() map[string]string { return map[string]string{"soundai": "Sound AI"} }
	// Registered before the Close cleanup so it runs after it (cleanups run last-in, first-out):
	// the tap goroutine reads micCallTail until Close stops it.
	oldTail := micCallTail
	micCallTail = 400 * time.Millisecond
	t.Cleanup(func() { micCallTail = oldTail })
	t.Cleanup(func() { r.h.Close("soundai") })

	var muted, playing, turning, calling atomic.Bool
	// callSeen reports each callBusy answer, so the test knows which side of a call's end the tap
	// handled a frame on instead of guessing from timing.
	callSeen := make(chan bool, 64)
	var tapCount atomic.Int32
	var activeTapCh atomic.Pointer[chan []int16]

	r.h.startMicWith(micDevice{
		listen: func(string) (<-chan []int16, func()) {
			ch := make(chan []int16, 16)
			tapCount.Add(1)
			activeTapCh.Store(&ch)
			return ch, func() {
				tapCount.Add(-1)
				activeTapCh.Store(nil)
				close(ch)
			}
		},
		muted:       func() bool { return muted.Load() },
		softwareCut: privacy.SoftwareCut,
		callBusy: func() bool {
			b := calling.Load()
			select {
			case callSeen <- b:
			default:
			}
			return b
		},
		speakerPlaying: func() bool { return playing.Load() },
		voiceTurn:      func() bool { return turning.Load() },
	})

	var hookHits atomic.Int32
	stopHook := MicListeningChanged.Listen(func(struct{}) { hookHits.Add(1) })
	defer stopHook()

	// Verify diagnostic HA entities are exposed on devices with microphones + add-on support.
	if addons.Supported() && layout.HasMicrophone() {
		ents := r.h.Entities()
		var bin *esphome.BinarySensor
		var names *esphome.TextSensor
		for _, e := range ents {
			switch e.Object() {
			case "addon_listening":
				bin = e.(*esphome.BinarySensor)
			case "addon_listening_names":
				names = e.(*esphome.TextSensor)
			}
		}
		if bin == nil || bin.Name != "Add-on listening" || bin.Category != esphome.CategoryDiagnostic {
			t.Fatalf("addon_listening entity = %+v", bin)
		}
		if names == nil || names.Name != "Add-on listening names" || names.Category != esphome.CategoryDiagnostic {
			t.Fatalf("addon_listening_names entity = %+v", names)
		}
		if bin.Get() || names.Get() != "" {
			t.Fatalf("initial sensor state = (%v, %q), want (false, \"\")", bin.Get(), names.Get())
		}
	}

	apiPath, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	micPath := filepath.Join(filepath.Dir(apiPath), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(ctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	defer mr.Close()

	// Before mic.start: no tap is active.
	if tapCount.Load() != 0 || r.h.MicListening() {
		t.Fatalf("before mic.start: tapCount=%d listening=%v", tapCount.Load(), r.h.MicListening())
	}

	st, err := c.MicStart(ctx)
	if err != nil || !st.Flowing || st.Reason != addonapi.MicReasonStarted {
		t.Fatalf("MicStart = %+v, %v", st, err)
	}
	eventuallyTrue(t, "tap active", func() bool { return tapCount.Load() == 1 && activeTapCh.Load() != nil })
	if !r.h.MicListening() || !slices.Equal(r.h.MicListeners(), []string{"Sound AI"}) {
		t.Errorf("MicListening=%v listeners=%v", r.h.MicListening(), r.h.MicListeners())
	}
	if !r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "Sound AI" {
		t.Errorf("HA sensors = (%v, %q), want (true, \"Sound AI\")", r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}
	if hookHits.Load() == 0 {
		t.Error("MicListeningChanged did not fire on start")
	}

	// Feed frames with both flags set until the mic.sock writer attaches and delivers one.
	playing.Store(true)
	turning.Store(true)
	want := micTestFrame(77)
	gotCh := make(chan addonapi.MicFrame, 4)
	errCh := make(chan error, 1)
	stopRead := make(chan struct{})
	defer close(stopRead)
	go func() {
		for {
			f, err := mr.ReadFrame()
			if err != nil {
				select {
				case errCh <- err:
				case <-stopRead:
				}
				return
			}
			select {
			case gotCh <- f:
			case <-stopRead:
				return
			}
		}
	}()

	var got addonapi.MicFrame
	deadline := time.Now().Add(3 * time.Second)
	for delivered := false; !delivered; {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for first frame on mic.sock")
		}
		select {
		case *activeTapCh.Load() <- want:
		default:
		}
		select {
		case got = <-gotCh:
			delivered = true
		case err := <-errCh:
			t.Fatalf("ReadFrame: %v", err)
		case <-time.After(10 * time.Millisecond):
		}
	}
	if !got.SpeakerPlaying() || !got.VoiceTurn() || !slices.Equal(got.Samples, want) {
		t.Errorf("frame = seq:%d flags:%#x sample0:%d", got.Seq, got.Flags, got.Samples[0])
	}

	// SoftwareCut via privacy.Hush(): frames fed while hushed must not reach mic.sock.
	releaseHush := privacy.Hush()
	defer releaseHush()
	*activeTapCh.Load() <- micTestFrame(888)
	waitEnd := time.After(60 * time.Millisecond)
	for draining := true; draining; {
		select {
		case f := <-gotCh:
			if f.Samples[0] == 888 {
				t.Fatalf("received frame during privacy.Hush (SoftwareCut): seq=%d", f.Seq)
			}
		case err := <-errCh:
			t.Fatalf("ReadFrame during hush: %v", err)
		case <-waitEnd:
			draining = false
		}
	}
	releaseHush()

	// A call, Drop In, intercom or talk through a camera: frames fed while one is up must not reach
	// mic.sock either.
	calling.Store(true)
	drainCallSeen(callSeen)
	*activeTapCh.Load() <- micTestFrame(777)
	waitCallSeen(t, callSeen, true)
	callEnd := time.After(60 * time.Millisecond)
	for draining := true; draining; {
		select {
		case f := <-gotCh:
			if f.Samples[0] == 777 {
				t.Fatalf("received frame during a call: seq=%d", f.Seq)
			}
		case err := <-errCh:
			t.Fatalf("ReadFrame during a call: %v", err)
		case <-callEnd:
			draining = false
		}
	}
	calling.Store(false)

	// Right after the call ends, a frame still in the tap's buffer from its last moments is held back
	// too (micCallTail), and frames flow again once the tail has passed.
	drainCallSeen(callSeen)
	*activeTapCh.Load() <- micTestFrame(776)
	waitCallSeen(t, callSeen, false)
	tailEnd := time.After(60 * time.Millisecond)
	for draining := true; draining; {
		select {
		case f := <-gotCh:
			if f.Samples[0] == 776 {
				t.Fatalf("received a frame right after a call ended: seq=%d", f.Seq)
			}
		case err := <-errCh:
			t.Fatalf("ReadFrame after a call: %v", err)
		case <-tailEnd:
			draining = false
		}
	}
	time.Sleep(micCallTail)

	// After Hush releases, frames flow again with updated flags.
	playing.Store(false)
	turning.Store(false)
	want2 := micTestFrame(99)
	*activeTapCh.Load() <- want2
	select {
	case f := <-gotCh:
		if f.SpeakerPlaying() || f.VoiceTurn() || !slices.Equal(f.Samples, want2) {
			t.Errorf("frame after hush = flags:%#x sample0:%d", f.Flags, f.Samples[0])
		}
	case err := <-errCh:
		t.Fatalf("ReadFrame after hush: %v", err)
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for frame after hush release")
	}

	// Mute tears down the tap and clears HA sensors.
	muted.Store(true)
	r.h.srv.MicMuted(true)
	eventuallyTrue(t, "tap stopped on mute", func() bool { return tapCount.Load() == 0 })
	if r.h.MicListening() || r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "" {
		t.Errorf("state while muted: listening=%v sensor=%v names=%q", r.h.MicListening(), r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}

	// Unmute brings the tap and HA sensors back.
	muted.Store(false)
	r.h.srv.MicMuted(false)
	eventuallyTrue(t, "tap resumed on unmute", func() bool { return tapCount.Load() == 1 })
	if !r.h.MicListening() || !r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "Sound AI" {
		t.Errorf("state after unmute: listening=%v sensor=%v names=%q", r.h.MicListening(), r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}

	// Removed closes mic.sock at once and stops the tap.
	r.h.Removed("soundai")
	eventuallyTrue(t, "tap stopped on Removed", func() bool { return tapCount.Load() == 0 })
	if _, err := os.Stat(micPath); !os.IsNotExist(err) {
		t.Errorf("mic.sock still exists after Removed: %v", err)
	}
	if r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "" {
		t.Errorf("HA sensors after Removed = (%v, %q)", r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}
}

// Mute listener registration happens before SetMic reads the initial mute state, so a mute change
// occurring right as SetMic reads the old state is queued behind s.micMu and applied rather than
// missed.
func TestHostMicWatchesMuteBeforeInitialRead(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newHostRig(t)
	r.g = addons.APIGrant{
		ID:   "soundai",
		Name: "Sound AI",
		UID:  uint32(os.Getuid()),
		Man: catalog.Manifest{
			ID: "soundai", Version: "0.1.0", Command: []string{"soundai"}, MemoryMB: 40, API: 1,
			Capabilities: []string{addonapi.CapMicListen},
		},
		Agreed:   catalog.Asks{Capabilities: []string{addonapi.CapMicListen}},
		Requires: []string{addonapi.LevelAPI1, addonapi.LevelMic1},
		BinDir:   filepath.Join(r.root, "meals", "bin"),
	}
	t.Cleanup(func() { r.h.Close("soundai") })

	var onMute atomic.Pointer[func(bool)]
	var readCount atomic.Int32
	muteApplied := make(chan struct{})

	r.h.startMicWith(micDevice{
		watchMuted: func(fn func(bool)) {
			if readCount.Load() != 0 {
				t.Errorf("watchMuted called after %d initial mute reads; want before SetMic reads Muted()", readCount.Load())
			}
			onMute.Store(&fn)
		},
		muted: func() bool {
			if readCount.Add(1) == 1 {
				fn := onMute.Load()
				if fn == nil {
					t.Error("muted() was read before watchMuted registered a listener")
					close(muteApplied)
					return false
				}
				// Simulate a mute change firing right after reading false while SetMic still holds
				// s.micMu: the listener blocks until SetMic finishes and then latches s.micMuted.
				go func() {
					(*fn)(true)
					close(muteApplied)
				}()
			}
			return false
		},
	})

	select {
	case <-muteApplied:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for concurrent mute transition to apply")
	}

	apiPath, err := r.h.Open(r.g)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := addonapi.Dial(ctx, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	st, err := c.MicStart(ctx)
	if err != nil || st.Flowing || st.Reason != addonapi.MicReasonMuted {
		t.Fatalf("MicStart after startup mute transition = %+v, %v, want {false, muted}", st, err)
	}
}

// Interleaved micActiveChanged calls must be serialized end-to-end so an earlier stop pausing
// during teardown can never overwrite a later start's HA sensors with false/empty while the tap is
// active.
func TestHostMicActiveChangedSerialized(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newHostRig(t)
	r.h.names = func() map[string]string { return map[string]string{"soundai": "Sound AI"} }

	var tapCount atomic.Int32
	inUnlisten := make(chan struct{})
	releaseUnlisten := make(chan struct{})
	var unlistenOnce atomic.Bool

	r.h.startMicWith(micDevice{
		listen: func(string) (<-chan []int16, func()) {
			ch := make(chan []int16, 4)
			tapCount.Add(1)
			return ch, func() {
				if unlistenOnce.CompareAndSwap(false, true) {
					close(inUnlisten)
					<-releaseUnlisten
				}
				tapCount.Add(-1)
				close(ch)
			}
		},
		muted: func() bool { return false },
	})

	// Start listening first.
	r.h.micActiveChanged([]string{"soundai"})
	if tapCount.Load() != 1 || !r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "Sound AI" {
		t.Fatalf("after start: tap=%d sensor=(%v,%q)", tapCount.Load(), r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}

	// Call 1 stops listening and pauses inside unlisten; while paused, Call 2 starts listening again.
	stopDone := make(chan struct{})
	go func() {
		defer close(stopDone)
		r.h.micActiveChanged(nil)
	}()
	select {
	case <-inUnlisten:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for stop to enter unlisten")
	}

	startDone := make(chan struct{})
	go func() {
		defer close(startDone)
		r.h.micActiveChanged([]string{"soundai"})
	}()
	// Give Call 2 a chance to run; it must block behind Call 1's update lock.
	select {
	case <-startDone:
		t.Fatal("concurrent micActiveChanged ran while stop was still in progress")
	case <-time.After(30 * time.Millisecond):
	}

	close(releaseUnlisten)
	for _, ch := range []chan struct{}{stopDone, startDone} {
		select {
		case <-ch:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for micActiveChanged goroutine")
		}
	}

	// Final state must reflect Call 2 (listening), never Call 1's stale false/empty.
	if tapCount.Load() != 1 {
		t.Errorf("tapCount = %d, want 1", tapCount.Load())
	}
	if !r.h.mic.listeningSensor.Get() || r.h.mic.namesSensor.Get() != "Sound AI" {
		t.Errorf("HA sensors = (%v, %q), want (true, \"Sound AI\")", r.h.mic.listeningSensor.Get(), r.h.mic.namesSensor.Get())
	}
	if got := r.h.MicListeners(); !slices.Equal(got, []string{"Sound AI"}) {
		t.Errorf("MicListeners = %v, want [Sound AI]", got)
	}
}

// drainCallSeen empties the callBusy answers recorded so far.
func drainCallSeen(ch <-chan bool) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// waitCallSeen waits until the tap has asked callBusy and got want: the frame just fed was handled
// on that side of a call's start or end.
func waitCallSeen(t *testing.T, ch <-chan bool, want bool) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case b := <-ch:
			if b == want {
				return
			}
		case <-deadline:
			t.Fatalf("the tap never handled a frame with callBusy=%v", want)
		}
	}
}

// Wake word take recording (takes.Get().Holding()) gates mic.sock frames just like calls so an
// add-on never hears takes audio and never receives takes-time seqRing entries.
func TestHostMicGatesTakesRecording(t *testing.T) {
	var holding atomic.Bool
	origPhone, origTalkback, origTakes := micPhoneBusy, micTalkbackBusy, micTakesHolding
	micPhoneBusy = func() bool { return false }
	micTalkbackBusy = func() bool { return false }
	micTakesHolding = func() bool { return holding.Load() }
	t.Cleanup(func() {
		micPhoneBusy, micTalkbackBusy, micTakesHolding = origPhone, origTalkback, origTakes
	})

	oldTail := micCallTail
	micCallTail = 50 * time.Millisecond
	t.Cleanup(func() { micCallTail = oldTail })

	dev := micDevice{
		muted:       func() bool { return false },
		softwareCut: func() bool { return false },
		callBusy:    micCallBusy,
	}
	var quietUntil time.Time

	if _, send := micFrameFlags(dev, &quietUntil); !send {
		t.Fatal("frame blocked before takes started")
	}

	holding.Store(true)
	if _, send := micFrameFlags(dev, &quietUntil); send {
		t.Fatal("frame allowed while takes.Holding() is true")
	}
	if quietUntil.IsZero() {
		t.Fatal("takes did not arm micCallTail quiet window")
	}

	// Right after takes ends, frames remain gated for micCallTail.
	holding.Store(false)
	if _, send := micFrameFlags(dev, &quietUntil); send {
		t.Fatal("frame allowed immediately after takes ended (within micCallTail)")
	}
	time.Sleep(micCallTail + 10*time.Millisecond)
	if _, send := micFrameFlags(dev, &quietUntil); !send {
		t.Fatal("frame still blocked after micCallTail elapsed")
	}
}
