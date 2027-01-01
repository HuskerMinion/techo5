package main

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

type fakeWakeHarness struct {
	c       *addonapi.Client
	mr      *addonapi.MicReader
	keys    *io.PipeWriter
	out     *syncBuffer
	done    chan error
	stopped bool
}

func startFakeWake(t *testing.T, ctx context.Context, wavPath string) *fakeWakeHarness {
	t.Helper()
	dir, err := os.MkdirTemp("", "afakewake")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })

	man := filepath.Join(dir, "addon.json")
	if err := os.WriteFile(man, []byte(`{"id":"custom-wake","version":"0.1.0","command":["custom-wake"],"ports":[],"root":false,
	 "memory_mb":40,"api":1,"capabilities":["mic.listen","wake.detect"]}`), 0o644); err != nil {
		t.Fatal(err)
	}

	in, keys := io.Pipe()
	out := &syncBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- runFake(man, "", filepath.Join(dir, "run"), "dot", nil, in, out, drawing{}, nil, wavPath)
	}()
	h := &fakeWakeHarness{keys: keys, out: out, done: done}
	t.Cleanup(func() {
		if !h.stopped {
			_ = keys.Close()
			<-done
		}
	})
	waitFor(t, out, "export TECHO5_ADDON_API=")
	apiPath := regexp.MustCompile(`TECHO5_ADDON_API=(\S+)`).FindStringSubmatch(out.String())[1]

	c, err := addonapi.Dial(ctx, apiPath)
	if err != nil {
		t.Fatal(err)
	}
	h.c = c
	t.Cleanup(func() { c.Close() })

	micPath := filepath.Join(filepath.Dir(apiPath), addonapi.MicSocketName)
	mr, err := addonapi.DialMic(ctx, micPath)
	if err != nil {
		t.Fatalf("DialMic: %v", err)
	}
	h.mr = mr
	t.Cleanup(func() { mr.Close() })

	return h
}

func (h *fakeWakeHarness) quit(t *testing.T) {
	t.Helper()
	h.stopped = true
	_, _ = io.WriteString(h.keys, "quit\n")
	if err := <-h.done; err != nil {
		t.Fatalf("runFake returned: %v", err)
	}
}

func (h *fakeWakeHarness) waitActive(t *testing.T, wantLen int) {
	t.Helper()
	deadline := time.After(3 * time.Second)
	for {
		select {
		case ev := <-h.c.Events():
			if wa, ok := addonapi.WakeActiveOf(ev); ok {
				if len(wa.Words) != wantLen {
					t.Fatalf("wake.active = %+v, want len %d", wa, wantLen)
				}
				return
			}
		case <-deadline:
			t.Fatalf("timed out waiting for wake.active len=%d", wantLen)
		}
	}
}

// With wake.detect and mic.listen, the fake registers words, emits wake.active on select/unselect,
// validates wake.report against live mic.sock frames, and enforces selection, refractory, and
// wake.report's burst-2 rate limit.
func TestTheFakeWakeSelectUnselectAndReport(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("the API refuses root")
	}
	oldPace := micFrameEvery
	micFrameEvery = 5 * time.Millisecond
	t.Cleanup(func() { micFrameEvery = oldPace })

	wavDir, err := os.MkdirTemp("", "afakewakewav")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(wavDir)

	samples := make([]int16, addonapi.MicFrameSamples)
	for i := range samples {
		samples[i] = int16(500 + i)
	}
	wavPath := filepath.Join(wavDir, "wake.wav")
	writeMonoWAV(t, wavPath, addonapi.MicSampleRate, samples)

	// Unselected wake.report is refused with busy (tested in its own run so it does not spend one
	// of the burst-2 wake.report tokens needed to exercise refractory back-to-back below).
	t.Run("unselected refused", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h := startFakeWake(t, ctx, wavPath)

		reg, err := h.c.WakeRegister(ctx, addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa", Languages: []string{"en"}})
		if err != nil {
			t.Fatalf("WakeRegister: %v", err)
		}
		if reg.WakeWordID != "addon_custom-wake:alexa" || reg.Active {
			t.Fatalf("WakeRegister = %+v, want inactive addon_custom-wake:alexa", reg)
		}
		if _, err := h.c.MicStart(ctx); err != nil {
			t.Fatalf("MicStart: %v", err)
		}
		f, err := h.mr.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if _, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f.Seq, Score: 0.9}); addonapi.CodeOf(err) != addonapi.CodeBusy {
			t.Fatalf("unselected WakeReport: got %v, want busy", err)
		}

		h.quit(t)
	})

	// Selected wake.report succeeds, an immediate second report hits 800 ms refractory (busy), a
	// third within 2 s hits wake.report's burst-2 rate limit (rate_limited), and unselect clears
	// the slot.
	t.Run("select report refractory and unselect", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h := startFakeWake(t, ctx, wavPath)

		if _, err := h.c.WakeRegister(ctx, addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa", Languages: []string{"en"}}); err != nil {
			t.Fatalf("WakeRegister: %v", err)
		}
		if _, err := h.c.MicStart(ctx); err != nil {
			t.Fatalf("MicStart: %v", err)
		}
		if _, err := h.mr.ReadFrame(); err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}

		// Keyboard "select alexa 1" sends wake.active and enables wake.report.
		_, _ = io.WriteString(h.keys, "select alexa 1\n")
		h.waitActive(t, 1)

		f, err := h.mr.ReadFrame()
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f.Seq, Offset: addonapi.WakeOffset(160), Score: 0.94, Cutoff: 0.85})
		if err != nil || !res.Accepted || res.Slot != 1 {
			t.Fatalf("selected WakeReport: res=%+v err=%v", res, err)
		}
		waitFor(t, h.out, "wake reported alexa (addon_custom-wake:alexa, slot 1")

		// Immediate second report (token 2 of burst 2) hits 800 ms refractory (busy).
		if _, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f.Seq, Score: 0.95}); addonapi.CodeOf(err) != addonapi.CodeBusy {
			t.Fatalf("refractory WakeReport: got %v, want busy", err)
		}

		// Immediate third report exceeds wake.report's burst of 2 (rate_limited).
		if _, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f.Seq, Score: 0.95}); addonapi.CodeOf(err) != addonapi.CodeRateLimited {
			t.Fatalf("3rd WakeReport: got %v, want rate_limited", err)
		}

		// Keyboard "unselect 1" sends empty wake.active.
		_, _ = io.WriteString(h.keys, "unselect 1\n")
		h.waitActive(t, 0)

		h.quit(t)
	})

	// A wake.report with stop on a later frame, within 2 s of an accepted wake of the same word, is
	// taken and logged as a stop (burst 2: the wake and the stop).
	t.Run("stop after a wake", func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		h := startFakeWake(t, ctx, wavPath)

		if _, err := h.c.WakeRegister(ctx, addonapi.WakeRegister{ID: "alexa", Phrase: "Alexa", Languages: []string{"en"}}); err != nil {
			t.Fatalf("WakeRegister: %v", err)
		}
		if _, err := h.c.MicStart(ctx); err != nil {
			t.Fatalf("MicStart: %v", err)
		}
		if _, err := h.mr.ReadFrame(); err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		_, _ = io.WriteString(h.keys, "select alexa 1\n")
		h.waitActive(t, 1)

		f, err := h.mr.ReadFrame()
		if err != nil {
			t.Fatal(err)
		}
		if res, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f.Seq, Score: 1}); err != nil || !res.Accepted {
			t.Fatalf("WakeReport: res=%+v err=%v", res, err)
		}
		f2, err := h.mr.ReadFrame()
		if err != nil {
			t.Fatal(err)
		}
		res, err := h.c.WakeReport(ctx, addonapi.WakeReport{ID: "alexa", Seq: f2.Seq, Score: 1, Stop: true})
		if err != nil || !res.Accepted || res.Slot != 1 {
			t.Fatalf("stop WakeReport: res=%+v err=%v", res, err)
		}
		waitFor(t, h.out, "stop reported alexa (addon_custom-wake:alexa, slot 1")

		h.quit(t)
	})
}
