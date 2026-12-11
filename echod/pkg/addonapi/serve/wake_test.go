package serve

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type stubWake struct {
	mu      sync.Mutex
	regs    map[string]addonapi.WakeRegister
	reports []WakeReport
	drops   []string
	reportR addonapi.WakeReportResult
	reportE error
}

func newStubWake() *stubWake {
	return &stubWake{
		regs:    map[string]addonapi.WakeRegister{},
		reportR: addonapi.WakeReportResult{Accepted: true},
	}
}

func (w *stubWake) Register(addonID string, req addonapi.WakeRegister) (addonapi.WakeRegisterResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.regs[req.ID] = req
	return addonapi.WakeRegisterResult{
		ID:         req.ID,
		WakeWordID: addonapi.WakeWordID(addonID, req.ID),
		Phrase:     req.Phrase + " (Test)",
	}, nil
}

func (w *stubWake) Unregister(_, localID string) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.regs[localID]; !ok {
		return addonapi.Errorf(addonapi.CodeNotFound, "no wake word %q", localID)
	}
	delete(w.regs, localID)
	return nil
}

func (w *stubWake) Status(addonID string) addonapi.WakeStatus {
	w.mu.Lock()
	defer w.mu.Unlock()
	out := addonapi.WakeStatus{Words: []addonapi.WakeWordStatus{}}
	for _, r := range w.regs {
		out.Words = append(out.Words, addonapi.WakeWordStatus{
			ID:         r.ID,
			WakeWordID: addonapi.WakeWordID(addonID, r.ID),
			Phrase:     r.Phrase + " (Test)",
		})
	}
	return out
}

func (w *stubWake) Report(_ string, r WakeReport) (addonapi.WakeReportResult, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.regs[r.LocalID]; !ok {
		return addonapi.WakeReportResult{}, addonapi.Errorf(addonapi.CodeNotFound, "unknown wake word %q", r.LocalID)
	}
	w.reports = append(w.reports, r)
	return w.reportR, w.reportE
}

func (w *stubWake) Drop(addonID string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.drops = append(w.drops, addonID)
	clear(w.regs)
}

func (w *stubWake) lastReport() (WakeReport, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.reports) == 0 {
		return WakeReport{}, false
	}
	return w.reports[len(w.reports)-1], true
}

func (w *stubWake) dropCount() int {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.drops)
}

// Capability gate: wake ops need BOTH wake.detect and mic.listen, and refuse with unavailable when
// the device has no microphone or wake sink.
func TestWakeCapabilityGate(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}

	for name, caps := range map[string][]string{
		"mic.listen only":  {addonapi.CapMicListen},
		"wake.detect only": {addonapi.CapWakeDetect},
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t, micGrant("only", caps...))
			t.Cleanup(func() { r.s.Close("only") })
			r.s.SetMic(&stubMic{})
			r.s.SetWake(newStubWake())

			c := r.dial()
			cctx := ctx(t)
			for op, fn := range map[string]func() error{
				"wake.register": func() error {
					_, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "foo", Phrase: "Foo"})
					return err
				},
				"wake.unregister": func() error { return c.WakeUnregister(cctx, "foo") },
				"wake.status":     func() error { _, err := c.WakeStatus(cctx); return err },
				"wake.report": func() error {
					_, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "foo", Seq: 1, Score: 0.9})
					return err
				},
			} {
				if err := fn(); addonapi.CodeOf(err) != addonapi.CodeDenied {
					t.Errorf("%s: got %v, want denied", op, err)
				}
			}
		})
	}

	// With both capabilities, missing mic or wake sink returns unavailable.
	r := newRig(t, micGrant("nomic", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("nomic") })
	r.s.SetWake(newStubWake())
	c := r.dial()
	if _, err := c.WakeStatus(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("without mic sink: got %v, want unavailable", err)
	}
	r.s.SetMic(&stubMic{})
	r.s.SetWake(nil)
	if _, err := c.WakeStatus(ctx(t)); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("without wake sink: got %v, want unavailable", err)
	}
}

// wake.register and wake.unregister enforce local id, phrase, and language tag validation.
func TestWakeRegisterAndUnregisterValidation(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	r.s.SetMic(&stubMic{})
	wk := newStubWake()
	r.s.SetWake(wk)
	c := r.dial()
	cctx := ctx(t)

	// Invalid registrations are refused with bad_request.
	tooManyLangs := make([]string, addonapi.MaxWakeLanguages+1)
	for i := range tooManyLangs {
		tooManyLangs[i] = "en"
	}

	badCases := []addonapi.WakeRegister{
		{ID: "", Phrase: "Hello"},
		{ID: "BadCaps", Phrase: "Hello"},
		{ID: "1digit", Phrase: "Hello"},
		{ID: "good", Phrase: "   "},
		{ID: "good", Phrase: strings.Repeat("a", addonapi.MaxWakePhrase+1)},
		{ID: "good", Phrase: "hello\nworld"},
		{ID: "good", Phrase: "hello\u202eworld"},
		{ID: "good", Phrase: "Hello", Languages: []string{"not_a_tag!"}},
		{ID: "good", Phrase: "Hello", Languages: tooManyLangs},
	}
	for i, tc := range badCases {
		r.advance(10 * time.Second)
		if _, err := c.WakeRegister(cctx, tc); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Errorf("case %d (%+v): got %v, want bad_request", i, tc, err)
		}
	}

	// Valid registration trims phrase and defaults languages to ["en"].
	r.advance(10 * time.Second)
	res, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "  Hey Jarvis  ", Tail: true})
	if err != nil {
		t.Fatalf("valid register: %v", err)
	}
	if res.ID != "jarvis" || res.WakeWordID != "addon_detector_jarvis" || res.Phrase != "Hey Jarvis (Test)" {
		t.Fatalf("register result = %+v", res)
	}
	wk.mu.Lock()
	saved := wk.regs["jarvis"]
	wk.mu.Unlock()
	if saved.Phrase != "Hey Jarvis" || !slices.Equal(saved.Languages, []string{"en"}) || !saved.Tail {
		t.Fatalf("saved registration = %+v", saved)
	}

	st, err := c.WakeStatus(cctx)
	if err != nil || len(st.Words) != 1 || st.Words[0].ID != "jarvis" {
		t.Fatalf("WakeStatus = %+v, err=%v", st, err)
	}

	r.advance(10 * time.Second)
	if err := c.WakeUnregister(cctx, "missing"); addonapi.CodeOf(err) != addonapi.CodeNotFound {
		t.Errorf("unregister unknown: got %v, want not_found", err)
	}
	r.advance(10 * time.Second)
	if err := c.WakeUnregister(cctx, "jarvis"); err != nil {
		t.Fatalf("unregister jarvis: %v", err)
	}
}

// wake.report validates sequence numbers against the mic.sock ring, enforces freshness and invalidation
// on mute/stop/drain/reconnect, and resolves exact sample offsets and timestamps.
func TestWakeReportValidationAgainstMicSock(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	advance := func(d time.Duration) time.Time {
		r.advance(d)
		return r.now()
	}

	r.s.SetMic(&stubMic{})
	wk := newStubWake()
	r.s.SetWake(wk)
	// Raise strike limit so this single test can exercise many bad reports without banning.
	savedStrikes := strikeLimit.Swap(200)
	t.Cleanup(func() { strikeLimit.Store(savedStrikes) })

	c := r.dial()
	cctx := ctx(t)
	if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}

	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mc, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatalf("DialMic: %v", err)
	}
	t.Cleanup(func() { mc.Close() })
	waitMicRing(t, r.s, "detector")

	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}

	// Push 5 frames at known sample positions and timestamps, draining mic.sock so the ring stays free.
	frameTime := make(map[uint64]time.Time)
	for i := range 5 {
		ts := advance(20 * time.Millisecond)
		r.s.PushMicFrameAt(makeFrame(int16(i)), 0, uint64(i)*addonapi.MicFrameSamples, ts)
		f, err := mc.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame %d: %v", i, err)
		}
		frameTime[f.Seq] = ts
	}

	// Default offset (nil) resolves to 320 -> samplePos + 320, EndAt == frameTime[5].
	res, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 5, Score: 0.91, Cutoff: 0.5})
	if err != nil || !res.Accepted {
		t.Fatalf("default offset report: res=%+v err=%v", res, err)
	}
	rep, _ := wk.lastReport()
	if rep.Offset != 320 || rep.EndSample != 5*320 || !rep.EndAt.Equal(frameTime[5]) {
		t.Fatalf("default offset resolved = %+v, want offset=320 endSample=%d endAt=%v", rep, 5*320, frameTime[5])
	}

	// Explicit offset=0 and start_seq=2, start_offset=160.
	advance(3 * time.Second) // refill wakeRep bucket (still within 4s freshness of frame 5)
	res, err = c.WakeReport(cctx, addonapi.WakeReport{
		ID:          "jarvis",
		Seq:         5,
		Offset:      addonapi.WakeOffset(0),
		StartSeq:    2,
		StartOffset: addonapi.WakeOffset(160),
		Score:       0.85,
		Cutoff:      0.5,
	})
	if err != nil || !res.Accepted {
		t.Fatalf("explicit offset=0 report: res=%+v err=%v", res, err)
	}
	rep, _ = wk.lastReport()
	// Frame 5 starts at 4*320 (1280) with offset 0; frame 2 starts at 320 with offset 160 (480).
	wantEndAt := frameTime[5].Add(-20 * time.Millisecond)
	if rep.Offset != 0 || rep.EndSample != 1280 || !rep.EndAt.Equal(wantEndAt) || !rep.HasStart || rep.StartSample != 480 {
		t.Fatalf("explicit offset=0 resolved = %+v, want endSample=1280 endAt=%v startSample=480", rep, wantEndAt)
	}

	// Invalid report payloads are refused with bad_request.
	for name, badReq := range map[string]addonapi.WakeReport{
		"zero seq":            {ID: "jarvis", Seq: 0, Score: 0.9},
		"future seq":          {ID: "jarvis", Seq: 99, Score: 0.9},
		"negative offset":     {ID: "jarvis", Seq: 5, Offset: addonapi.WakeOffset(-1), Score: 0.9},
		"offset > 320":        {ID: "jarvis", Seq: 5, Offset: addonapi.WakeOffset(321), Score: 0.9},
		"zero score":          {ID: "jarvis", Seq: 5, Score: 0},
		"score > 1":           {ID: "jarvis", Seq: 5, Score: 1.1},
		"cutoff < 0":          {ID: "jarvis", Seq: 5, Score: 0.9, Cutoff: -0.1},
		"start_offset no seq": {ID: "jarvis", Seq: 5, StartOffset: addonapi.WakeOffset(10), Score: 0.9},
		"start_seq >= seq":    {ID: "jarvis", Seq: 5, Offset: addonapi.WakeOffset(100), StartSeq: 5, StartOffset: addonapi.WakeOffset(100), Score: 0.9},
		"start_seq unknown":   {ID: "jarvis", Seq: 5, StartSeq: 999, Score: 0.9},
	} {
		advance(5 * time.Second)
		// Refresh a current frame so frame 5 isn't rejected for wall-clock expiry on later subcases.
		ts := advance(20 * time.Millisecond)
		r.s.PushMicFrameAt(makeFrame(10), 0, 1000, ts)
		f, _ := mc.ReadFrame()
		if badReq.Seq == 5 {
			badReq.Seq = f.Seq
			if badReq.StartSeq == 5 {
				badReq.StartSeq = f.Seq
			}
		}
		if _, err := c.WakeReport(cctx, badReq); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Errorf("%s: got %v, want bad_request", name, err)
		}
	}

	// Wall-clock expiry: > 4 s after frame capture is refused.
	ts := advance(5 * time.Second)
	r.s.PushMicFrameAt(makeFrame(20), 0, 2000, ts)
	f, _ := mc.ReadFrame()
	advance(addonapi.WakeFreshness + time.Second)
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("expired seq: got %v, want bad_request", err)
	}

	// MicMuted(true) clears seqRing so a frame sent just before mute is refused.
	ts = advance(5 * time.Second)
	r.s.PushMicFrameAt(makeFrame(30), 0, 3000, ts)
	f, _ = mc.ReadFrame()
	r.s.MicMuted(true)
	r.s.MicMuted(false)
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("pre-mute seq: got %v, want bad_request", err)
	}

	// MicDrain clears seqRing too.
	ts = advance(5 * time.Second)
	r.s.PushMicFrameAt(makeFrame(40), 0, 4000, ts)
	f, _ = mc.ReadFrame()
	r.s.MicDrain()
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("pre-drain seq: got %v, want bad_request", err)
	}

	// mic.stop clears seqRing.
	ts = advance(5 * time.Second)
	r.s.PushMicFrameAt(makeFrame(50), 0, 5000, ts)
	f, _ = mc.ReadFrame()
	if _, err := c.MicStop(cctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Errorf("pre-stop seq: got %v, want bad_request", err)
	}
}

// wake.register and wake.report enforce their rate-limit buckets, and wake.active / disconnect drop
// work as specified.
func TestWakeRateLimitsActiveAndDrop(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	fixedNow := r.now()
	r.s.SetMic(&stubMic{})
	wk := newStubWake()
	r.s.SetWake(wk)

	c := r.dial()
	cctx := ctx(t)

	// Burst of 8 wake.register calls succeeds; 9th is rate_limited.
	for i := range addonapi.WakeRegisterBurst {
		ch := rune('a' + i)
		id := string(ch) + "_word"
		if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: id, Phrase: "Word " + id}); err != nil {
			t.Fatalf("register %d: %v", i, err)
		}
	}
	if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "ninth", Phrase: "Ninth"}); addonapi.CodeOf(err) != addonapi.CodeRateLimited {
		t.Fatalf("9th register: got %v, want rate_limited", err)
	}

	// Burst of 2 wake.report calls succeeds; 3rd is rate_limited.
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mc, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatalf("DialMic: %v", err)
	}
	t.Cleanup(func() { mc.Close() })
	waitMicRing(t, r.s, "detector")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}
	r.s.PushMicFrameAt(makeFrame(1), 0, 0, fixedNow)
	f, err := mc.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	for i := range addonapi.WakeReportBurst {
		if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9}); err != nil {
			t.Fatalf("report %d: %v", i, err)
		}
	}
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeRateLimited {
		t.Fatalf("3rd report: got %v, want rate_limited", err)
	}

	// wake.active event reaches the add-on.
	r.s.WakeActive("detector", []addonapi.WakeActiveWord{{ID: "a_word", Slot: 1}})
	waitActive := func() addonapi.WakeActive {
		t.Helper()
		deadline := time.After(3 * time.Second)
		for {
			select {
			case ev := <-c.Events():
				if wa, ok := addonapi.WakeActiveOf(ev); ok {
					return wa
				}
			case <-deadline:
				t.Fatal("timed out waiting for wake.active")
			}
		}
	}
	if wa := waitActive(); len(wa.Words) != 1 || wa.Words[0].ID != "a_word" || wa.Words[0].Slot != 1 {
		t.Fatalf("wake.active = %+v", wa)
	}

	// Reconnect before closing the first connection does not drop the add-on's words.
	c2 := r.dial()
	c.Close()
	time.Sleep(50 * time.Millisecond)
	if wk.dropCount() != 0 {
		t.Fatalf("closing first of two connections dropped wake words (%d drops)", wk.dropCount())
	}

	// Closing the last connection calls Drop once.
	c2.Close()
	waitUntil := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitUntil) {
		if wk.dropCount() == 1 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("dropCount = %d, want 1 after last connection closed", wk.dropCount())
}
