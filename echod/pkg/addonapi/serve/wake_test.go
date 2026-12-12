package serve

import (
	"context"
	"encoding/json"
	"log/slog"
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
	if res.ID != "jarvis" || res.WakeWordID != "addon_detector:jarvis" || res.Phrase != "Hey Jarvis (Test)" {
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

	// stop reaches the device's side with the frame resolved as for a wake.
	if res, err = c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 5, Offset: addonapi.WakeOffset(160), Score: 1, Stop: true}); err != nil || !res.Accepted {
		t.Fatalf("stop report: res=%+v err=%v", res, err)
	}
	rep, _ = wk.lastReport()
	if !rep.Stop || rep.EndSample != 4*320+160 {
		t.Fatalf("stop report resolved = %+v, want stop with endSample=%d", rep, 4*320+160)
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

	// A stop has its own allowance: taken with the wake budget spent, and refused past its own burst
	// without a strike; a stop never spends the wake budget either.
	strikes := func() int {
		r.s.mu.Lock()
		defer r.s.mu.Unlock()
		return len(r.s.addons["detector"].strikes)
	}
	before := strikes()
	for i := range addonapi.WakeStopBurst {
		if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9, Stop: true}); err != nil {
			t.Fatalf("stop %d with the wake budget spent: %v", i, err)
		}
	}
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9, Stop: true}); addonapi.CodeOf(err) != addonapi.CodeRateLimited {
		t.Fatalf("stop past its burst: got %v, want rate_limited", err)
	}
	if got := strikes(); got != before {
		t.Fatalf("a refused stop added a strike: %d, was %d", got, before)
	}
	r.s.mu.Lock()
	r.s.addons["detector"].wakeRep = bucket{rate: 1 / addonapi.WakeReportEvery.Seconds(), burst: addonapi.WakeReportBurst}
	r.s.addons["detector"].wakeStop = bucket{rate: 1 / addonapi.WakeStopEvery.Seconds(), burst: addonapi.WakeStopBurst}
	r.s.mu.Unlock()
	for i := range addonapi.WakeStopBurst {
		if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9, Stop: true}); err != nil {
			t.Fatalf("stop %d: %v", i, err)
		}
	}
	for i := range addonapi.WakeReportBurst {
		if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "a_word", Seq: f.Seq, Score: 0.9}); err != nil {
			t.Fatalf("report %d after stops: %v", i, err)
		}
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
	waitConn := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitConn) && r.s.Connected("detector") != 1 {
		time.Sleep(5 * time.Millisecond)
	}
	if got := r.s.Connected("detector"); got != 1 {
		t.Fatalf("Connected = %d, want 1 after closing first connection", got)
	}
	if _, err := c2.WakeStatus(cctx); err != nil {
		t.Fatalf("c2 WakeStatus after closing first connection: %v", err)
	}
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

// PushMicFrame (unknown sample position) never records sequence entries for wake.report, and
// PushMicFrameAt records entries only when written to mic.sock so queued/unwritten frames are
// refused as future sequence numbers.
func TestWakeReportRejectsUnknownPosAndQueuedFrames(t *testing.T) {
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

	// 1. PushMicFrame does not supply a sample position, so wake.report must refuse its seq.
	r.s.PushMicFrame(makeFrame(1), 0)
	f1, err := mc.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f1.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("PushMicFrame seq %d: got %v, want bad_request", f1.Seq, err)
	}

	// 2. PushMicFrameAt records only on write: pause serveMicConn before write, push two frames
	// (seq 2 popped-but-unwritten, seq 3 still queued in micRing), and verify both are refused.
	popped := make(chan struct{})
	release := make(chan struct{})
	var popOnce, relOnce sync.Once
	relFn := func() { relOnce.Do(func() { close(release) }) }
	t.Cleanup(relFn)
	hook := func() {
		popOnce.Do(func() {
			micBeforeWrite.Store(nil)
			close(popped)
			<-release
		})
	}
	micBeforeWrite.Store(&hook)
	t.Cleanup(func() { micBeforeWrite.Store(nil) })

	r.advance(5 * time.Second)
	ts2 := r.now()
	r.s.PushMicFrameAt(makeFrame(2), 0, 320, ts2)
	select {
	case <-popped:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for serveMicConn to pop frame 2")
	}
	ts3 := ts2.Add(20 * time.Millisecond)
	r.s.PushMicFrameAt(makeFrame(3), 0, 640, ts3)

	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 2, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("unwritten popped seq 2: got %v, want bad_request", err)
	}
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 3, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("queued seq 3: got %v, want bad_request", err)
	}

	// Release the writer, read both written frames, and verify seq 3 is now accepted.
	relFn()
	if _, err := mc.ReadFrame(); err != nil {
		t.Fatal(err)
	}
	f3, err := mc.ReadFrame()
	if err != nil {
		t.Fatal(err)
	}
	if f3.Seq != 3 {
		t.Fatalf("got seq %d, want 3", f3.Seq)
	}
	r.advance(2 * time.Second) // refill one wake.report token while staying within 4 s freshness of ts3
	if res, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: f3.Seq, Score: 0.9}); err != nil || !res.Accepted {
		t.Fatalf("written seq %d: res=%+v err=%v", f3.Seq, res, err)
	}
}

// Frame-count staleness: a frame more than WakeFreshnessFrames (200) behind latestSeq is refused
// even when its wall-clock age is still well under WakeFreshness (4 s).
func TestWakeReportFrameCountStaleness(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	r.s.SetMic(&stubMic{})
	r.s.SetWake(newStubWake())

	c := r.dial()
	cctx := ctx(t)
	if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mc, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mc.Close() })
	waitMicRing(t, r.s, "detector")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}

	total := addonapi.WakeFreshnessFrames + 5 // 205 frames, ~205 ms wall-clock span (< 4 s)
	var latest uint64
	for i := range total {
		r.advance(time.Millisecond)
		r.s.PushMicFrameAt(makeFrame(int16(i)), 0, uint64(i)*addonapi.MicFrameSamples, r.now())
		f, err := mc.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame %d: %v", i, err)
		}
		latest = f.Seq
	}

	// Seq 1 is 204 frames behind latest (> 200) -> refused on the frame-count branch.
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 1, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest || !strings.Contains(err.Error(), "frames") {
		t.Fatalf("stale frame-count seq 1: got %v, want bad_request naming frames", err)
	}

	// Exactly WakeFreshnessFrames behind latest -> accepted.
	boundary := latest - uint64(addonapi.WakeFreshnessFrames)
	if res, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: boundary, Score: 0.9}); err != nil || !res.Accepted {
		t.Fatalf("boundary seq %d: res=%+v err=%v", boundary, res, err)
	}
}

// When mic.sock drops frames because an add-on falls behind, dropped sequence numbers are refused
// and subsequent frames still map to their exact true sample position in the device's PCM stream.
func TestWakeReportSlicingAcrossDroppedMicFrames(t *testing.T) {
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
	if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}
	micPath := filepath.Join(filepath.Dir(r.path), addonapi.MicSocketName)
	mc, err := addonapi.DialMic(cctx, micPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { mc.Close() })
	connRing := waitMicRing(t, r.s, "detector")
	if _, err := c.MicStart(cctx); err != nil {
		t.Fatal(err)
	}

	// Build a continuous 24-frame PCM stream where frame i is filled with int16(1000+i).
	const totalFrames = 24
	pcm := make([]int16, totalFrames*addonapi.MicFrameSamples)
	frameOf := func(i int) []int16 {
		s := pcm[i*addonapi.MicFrameSamples : (i+1)*addonapi.MicFrameSamples]
		for j := range s {
			s[j] = int16(1000 + i)
		}
		return s
	}

	// Pause the writer on frame 0 (seq 1) so frames 1..20 overflow the 16-frame micRing and drop 4.
	popped := make(chan struct{})
	release := make(chan struct{})
	var popOnce, relOnce sync.Once
	relFn := func() { relOnce.Do(func() { close(release) }) }
	t.Cleanup(relFn)
	hook := func() {
		popOnce.Do(func() {
			micBeforeWrite.Store(nil)
			close(popped)
			<-release
		})
	}
	micBeforeWrite.Store(&hook)
	t.Cleanup(func() { micBeforeWrite.Store(nil) })

	r.s.PushMicFrameAt(frameOf(0), 0, 0, r.now())
	select {
	case <-popped:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for writer to pop frame 0")
	}
	for i := 1; i <= 20; i++ {
		r.advance(20 * time.Millisecond)
		r.s.PushMicFrameAt(frameOf(i), 0, uint64(i)*addonapi.MicFrameSamples, r.now())
	}
	if dropped := connRing.droppedCount(); dropped != 4 {
		t.Fatalf("dropped = %d, want 4", dropped)
	}
	relFn()

	// Drain the 17 delivered frames (seq 1..17).
	for i := range 17 {
		f, err := mc.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame %d: %v", i, err)
		}
		if f.Seq != uint64(i+1) {
			t.Fatalf("frame %d seq = %d, want %d", i, f.Seq, i+1)
		}
	}

	// Push frames 21..23 (seq 22..24) after the 4 dropped frames (seq 18..21).
	var postDrop addonapi.MicFrame
	for i := 21; i < totalFrames; i++ {
		r.advance(20 * time.Millisecond)
		r.s.PushMicFrameAt(frameOf(i), 0, uint64(i)*addonapi.MicFrameSamples, r.now())
		f, err := mc.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame post-drop %d: %v", i, err)
		}
		if i == 21 {
			postDrop = f
		}
	}
	if postDrop.Seq != 22 {
		t.Fatalf("first post-drop seq = %d, want 22", postDrop.Seq)
	}

	// Dropped seq 18 is refused.
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 18, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("dropped seq 18: got %v, want bad_request", err)
	}

	// Post-drop seq 22 at offset 160 resolves to true sample 21*320 + 160 with zero drift.
	res, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: postDrop.Seq, Offset: addonapi.WakeOffset(160), Score: 0.9})
	if err != nil || !res.Accepted {
		t.Fatalf("post-drop report: res=%+v err=%v", res, err)
	}
	rep, _ := wk.lastReport()
	wantSample := uint64(21*addonapi.MicFrameSamples + 160)
	if rep.EndSample != wantSample {
		t.Fatalf("EndSample = %d, want %d", rep.EndSample, wantSample)
	}
	sliced := pcm[rep.EndSample:]
	if sliced[0] != 1021 || sliced[159] != 1021 || sliced[160] != 1022 {
		t.Fatalf("sliced PCM boundary = [%d, ..., %d, %d], want [1021, ..., 1021, 1022]", sliced[0], sliced[159], sliced[160])
	}
}

// 20 wake rate-limit strikes within strikeWindow disconnect and ban the add-on for banFor.
func TestWakeRateLimitBan(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	r.s.SetMic(&stubMic{})
	r.s.SetWake(newStubWake())

	c := r.dial()
	cctx := ctx(t)

	// Drain WakeRegisterBurst (8).
	for i := range addonapi.WakeRegisterBurst {
		ch := rune('a' + i)
		id := string(ch) + "_word"
		if _, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: id, Phrase: "Word " + id}); err != nil {
			t.Fatalf("burst register %d: %v", i, err)
		}
	}

	// Send strikeLimit (20) more wake.register calls spaced 100 ms apart so the 20 req/s connection
	// bucket never trips while the 1-per-5s wake.register bucket stays empty and issues 20 strikes.
	for i := range int(strikeLimit.Load()) {
		r.advance(100 * time.Millisecond)
		_, err := c.WakeRegister(cctx, addonapi.WakeRegister{ID: "over", Phrase: "Over"})
		if i < int(strikeLimit.Load())-1 && addonapi.CodeOf(err) != addonapi.CodeRateLimited {
			t.Fatalf("strike %d: got %v, want rate_limited", i+1, err)
		}
	}

	select {
	case <-c.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("add-on was not disconnected after 20 wake rate-limit strikes")
	}
	if _, banned := r.s.Banned("detector"); !banned {
		t.Fatal("add-on is not marked banned after 20 wake strikes")
	}
	if _, err := addonapi.Dial(cctx, r.path); err == nil {
		t.Fatal("banned add-on was allowed to reconnect")
	}
	r.advance(banFor + time.Second)
	if _, banned := r.s.Banned("detector"); banned {
		t.Fatal("add-on stayed banned past banFor")
	}
}

type wakeLogEntry struct {
	msg   string
	attrs map[string]any
}

type wakeLogHandler struct {
	mu      sync.Mutex
	entries []wakeLogEntry
}

func (h *wakeLogHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *wakeLogHandler) Handle(_ context.Context, rec slog.Record) error {
	attrs := map[string]any{}
	rec.Attrs(func(a slog.Attr) bool {
		attrs[a.Key] = a.Value.Any()
		return true
	})
	h.mu.Lock()
	h.entries = append(h.entries, wakeLogEntry{msg: rec.Message, attrs: attrs})
	h.mu.Unlock()
	return nil
}

func (h *wakeLogHandler) WithAttrs([]slog.Attr) slog.Handler { return h }
func (h *wakeLogHandler) WithGroup(string) slog.Handler      { return h }

func (h *wakeLogHandler) matching(msg string) []wakeLogEntry {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []wakeLogEntry
	for _, e := range h.entries {
		if e.msg == msg {
			out = append(out, e)
		}
	}
	return out
}

// Repeated wake.report refusals are throttled to at most one warning log line per logEvery (1 m)
// per add-on and reason, reporting left_out_since_last on the next logged line.
func TestWakeRefusalLoggingThrottled(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	handler := &wakeLogHandler{}
	prev := slog.Default()
	slog.SetDefault(slog.New(handler))
	t.Cleanup(func() { slog.SetDefault(prev) })

	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.freeze()
	r.s.SetMic(&stubMic{})
	r.s.SetWake(newStubWake())

	c := r.dial()
	cctx := ctx(t)

	const msg = "addonapi: invalid wake.report refused"
	for i := range 5 {
		if i > 0 {
			r.advance(3 * time.Second)
		}
		if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 999, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
			t.Fatalf("refused report %d: got %v, want bad_request", i, err)
		}
	}
	if got := handler.matching(msg); len(got) != 1 {
		t.Fatalf("logged %d refusal lines within logEvery, want 1", len(got))
	}

	r.advance(logEvery + time.Second)
	if _, err := c.WakeReport(cctx, addonapi.WakeReport{ID: "jarvis", Seq: 999, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBadRequest {
		t.Fatalf("refused report after logEvery: got %v, want bad_request", err)
	}
	got := handler.matching(msg)
	if len(got) != 2 {
		t.Fatalf("logged %d refusal lines after logEvery, want 2", len(got))
	}
	if suppressed, ok := got[1].attrs["left_out_since_last"].(int64); !ok || suppressed != 4 {
		t.Fatalf("left_out_since_last = %v (%T), want int64(4)", got[1].attrs["left_out_since_last"], got[1].attrs["left_out_since_last"])
	}
}

type deadlockWake struct {
	*stubWake
	onRegister func(addonID string, req addonapi.WakeRegister)
}

func (w *deadlockWake) Register(addonID string, req addonapi.WakeRegister) (addonapi.WakeRegisterResult, error) {
	if w.onRegister != nil {
		w.onRegister(addonID, req)
	}
	return w.stubWake.Register(addonID, req)
}

// Emitting wake.active while wakeMu is held to an add-on whose c.out queue is full must not
// deadlock by calling c.close -> wakeDrop -> wakeMu.Lock synchronously on the same goroutine.
func TestWakeFullOutQueueNoDeadlock(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("detector") })
	r.s.SetMic(&stubMic{})

	regDone := make(chan struct{})
	base := newStubWake()
	wk := &deadlockWake{
		stubWake: base,
		onRegister: func(addonID string, req addonapi.WakeRegister) {
			defer close(regDone)
			r.s.mu.Lock()
			var sc *conn
			if a := r.s.addons[addonID]; a != nil {
				for c := range a.conns {
					sc = c
					break
				}
			}
			r.s.mu.Unlock()
			if sc == nil {
				return
			}
			big, err := addonapi.Marshal(addonapi.Event{
				Event: "settings",
				Data:  json.RawMessage(`{"pad":"` + strings.Repeat("x", 60<<10) + `"}`),
			})
			if err != nil {
				return
			}
			// Fill the unread socket buffer and c.out so the next c.send hits default.
		fill:
			for range outQueue * 16 {
				select {
				case sc.out <- big:
				case <-time.After(50 * time.Millisecond):
					break fill
				}
			}
			// Runs synchronously while wakeRegisterOp holds r.s.wakeMu.
			r.s.WakeActive(addonID, []addonapi.WakeActiveWord{{ID: req.ID, Slot: 1}})
		},
	}
	r.s.SetWake(wk)

	w := r.raw()
	w.send(`{"id":1,"op":"hello","args":{"api":1}}`)
	w.read()
	w.send(`{"id":2,"op":"wake.register","args":{"id":"jarvis","phrase":"Hey Jarvis"}}`)

	select {
	case <-regDone:
	case <-time.After(5 * time.Second):
		t.Fatal("wake.register deadlocked when emitting wake.active to a full c.out")
	}
	eventually(t, "unread add-on disconnected and dropped", func() bool {
		return r.s.Connected("detector") == 0 && base.dropCount() == 1
	})
}

// Stale grants (after an add-on restarts and installs a replacement grant a2) must not wipe a2's
// registered wake words via delayed wakeDrop(a1, false/true) or wakeUnregisterOp, and a closed
// connection must not unregister a live word.
func TestWakeStaleGrantCannotDropOrUnregister(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	grant := micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect)
	r := newRig(t, grant)
	t.Cleanup(func() { r.s.Close("detector") })
	r.s.SetMic(&stubMic{})
	wk := newStubWake()
	r.s.SetWake(wk)

	cctx := ctx(t)
	c1 := r.dial()
	if _, err := c1.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}
	r.s.mu.Lock()
	a1 := r.s.addons["detector"]
	r.s.mu.Unlock()

	// Restart the add-on so a2 replaces a1, then register fresh words on a2.
	path2, err := r.s.Open(grant("detector"))
	if err != nil {
		t.Fatal(err)
	}
	c2, err := addonapi.Dial(cctx, path2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2.Close() })
	if _, err := c2.WakeRegister(cctx, addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}
	r.s.mu.Lock()
	a2 := r.s.addons["detector"]
	r.s.mu.Unlock()

	dropsBefore := wk.dropCount()
	// Delayed disconnect or force-drop from stale grant a1 must be ignored.
	r.s.wakeDrop(a1, false)
	r.s.wakeDrop(a1, true)
	if got := wk.dropCount(); got != dropsBefore {
		t.Fatalf("stale grant wakeDrop called sink.Drop: got %d drops, want %d", got, dropsBefore)
	}

	// Stale grant a1 attempting wake.unregister must be refused without touching a2's word.
	staleConn := &conn{s: r.s, a: a1, gone: make(chan struct{})}
	req := addonapi.Request{ID: 1, Op: addonapi.OpWakeUnregister, Args: []byte(`{"id":"jarvis"}`)}
	if _, err := r.s.wakeUnregisterOp(staleConn, req); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("stale grant wakeUnregisterOp: got %v, want unavailable", err)
	}

	// A closed connection on the live grant a2 must also be refused.
	closedGone := make(chan struct{})
	close(closedGone)
	closedConn := &conn{s: r.s, a: a2, gone: closedGone}
	if _, err := r.s.wakeUnregisterOp(closedConn, req); addonapi.CodeOf(err) != addonapi.CodeUnavailable {
		t.Fatalf("closed conn wakeUnregisterOp: got %v, want unavailable", err)
	}

	// a2's word must remain registered throughout.
	st, err := c2.WakeStatus(cctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Words) != 1 || st.Words[0].ID != "jarvis" {
		t.Fatalf("a2 WakeStatus = %+v, want jarvis still registered", st.Words)
	}
}

// An add-on reopened under the same id starts with none of an earlier grant's words, even when that
// grant's own drop never ran (a restart that installed the new grant first, or an update that no
// longer asks for wake.detect): Open drops them before the new grant can register, so a word nothing
// can report or unregister is never left loaded in the owner's slot ([ring]'s review).
func TestOpenDropsTheEarlierGrantsWords(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	r := newRig(t, micGrant("detector", addonapi.CapMicListen, addonapi.CapWakeDetect))
	t.Cleanup(func() { r.s.Close("leftover") })
	wk := newStubWake()
	r.s.SetWake(wk)
	// Words left under "leftover" with no grant of it open: what a lost race leaves behind.
	if _, err := wk.Register("leftover", addonapi.WakeRegister{ID: "jarvis", Phrase: "Hey Jarvis"}); err != nil {
		t.Fatal(err)
	}
	// The update no longer asks for wake.detect.
	if _, err := r.s.Open(Grant{ID: "leftover", UID: uint32(os.Getuid()), Caps: []string{addonapi.CapMicListen}}); err != nil {
		t.Fatal(err)
	}
	wk.mu.Lock()
	defer wk.mu.Unlock()
	if len(wk.regs) != 0 {
		t.Fatalf("the earlier grant's words outlived it: %v", wk.regs)
	}
}
