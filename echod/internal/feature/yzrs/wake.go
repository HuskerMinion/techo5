//go:build !dot && !spot

package yzrs

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sync/atomic"
	"time"

	"github.com/zserge/microwakeword"
	"github.com/zserge/microwakeword/audiofrontend"

	"github.com/HuskerMinion/techo5/echod/internal/feature/mute"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
	core "github.com/HuskerMinion/techo5/echod/internal/yzrs"
)

// Phase 3B: YZRS listens for its own wake word, on the same microphones as the
// PTT and without touching upstream's detection (which keeps whatever Home
// Assistant chose). A detection only asks the PC to open a turn over /ptt; the
// audio before it is never kept or sent. Only microWakeWord models are used, the
// kind upstream runs on this device as well.

// wakeSettings live in their own small file so the owner's dashboard settings
// are never rewritten. A missing file means on, with the trial word.
type wakeSettings struct {
	Off    bool    `json:"off"`
	Model  string  `json:"model"`
	Cutoff float64 `json:"cutoff"`
}

const (
	defaultWakeModel = "hey_jarvis" // the owner's trial word (2026-12-05) until the custom one is ready
	wakeHold         = 800 * time.Millisecond
)

var (
	wakeFile = filepath.Join(layout.StateDir, "yzrs-wake.json")
	// The owner's own models go here, ahead of the ones upstream installed.
	wakeModelDir = filepath.Join(layout.StateDir, "yzrs-wake")
	wakeOff      atomic.Bool
)

func loadWakeSettings() wakeSettings {
	s := wakeSettings{Model: defaultWakeModel, Cutoff: wakeDefaultCutoff()}
	raw, err := os.ReadFile(wakeFile)
	if err == nil && json.Unmarshal(raw, &s) != nil {
		slog.Warn("yzrs wake settings unreadable, using the defaults")
		s = wakeSettings{Model: defaultWakeModel, Cutoff: wakeDefaultCutoff()}
	}
	if s.Model == "" {
		s.Model = defaultWakeModel
	}
	if s.Cutoff <= 0 || s.Cutoff >= 1 {
		s.Cutoff = wakeDefaultCutoff()
	}
	return s
}

// wakeDefaultCutoff is upstream's default sensitivity, so the trial starts where
// upstream does (the owner changes it, not this code).
func wakeDefaultCutoff() float64 { return 0.85 }

func saveWakeSettings(s wakeSettings) error {
	raw, err := json.Marshal(s)
	if err != nil {
		return err
	}
	tmp := wakeFile + ".tmp"
	if err := os.WriteFile(tmp, raw, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, wakeFile)
}

// WakeOn reports whether the wake word is listened for.
func (f *Feature) WakeOn() bool { return !wakeOff.Load() }

// ToggleWake switches the wake word on or off from the VOICE tab and keeps the
// choice across restarts.
func (f *Feature) ToggleWake() {
	s := loadWakeSettings()
	s.Off = !wakeOff.Load()
	wakeOff.Store(s.Off)
	if err := saveWakeSettings(s); err != nil {
		slog.Warn("yzrs wake setting not saved")
	}
	slog.Info("yzrs wake switched", "on", !s.Off)
}

// findWakeModel looks in the owner's folder first, then in upstream's models.
func findWakeModel(id string) (wake.Model, error) {
	for _, dir := range []string{wakeModelDir, layout.ModelDir} {
		models, err := wake.Installed(dir)
		if err != nil {
			continue
		}
		for _, m := range models {
			if m.ID == id {
				if m.Kind != wake.KindMicroWakeWord {
					return wake.Model{}, fmt.Errorf("wake word %s is not a microWakeWord model", id)
				}
				return m, nil
			}
		}
	}
	return wake.Model{}, fmt.Errorf("wake word %s not installed", id)
}

// wakeScorer turns microphone frames into the model's score, the way upstream's
// microWakeWord backend does it (one front end, quantized features, the
// detector's sliding average), so the scores mean the same thing.
type wakeScorer struct {
	det          *microwakeword.Detector
	fe           *audiofrontend.Frontend
	buf          []int16
	window, step int
}

func newWakeScorer(m wake.Model) (s *wakeScorer, err error) {
	defer func() {
		if r := recover(); r != nil {
			s, err = nil, fmt.Errorf("wake: damaged model %s: %v", m.ID, r)
		}
	}()
	cfg := m.Config
	cfg.ProbabilityCutoff = 1.1 // the threshold is ours
	det, err := microwakeword.NewDetector(cfg)
	if err != nil {
		return nil, err
	}
	stepMs := cfg.FeaturesStepMs
	if stepMs == 0 {
		stepMs = 20
	}
	fc := audiofrontend.DefaultConfig(stepMs)
	return &wakeScorer{det: det, fe: audiofrontend.New(fc),
		window: fc.SampleRate * fc.WindowSizeMs / 1000, step: fc.SampleRate * fc.StepSizeMs / 1000}, nil
}

func (w *wakeScorer) feed(frame []int16) float64 {
	w.buf = append(w.buf, frame...)
	for len(w.buf) >= w.window {
		raw := w.fe.ProcessFrame(w.buf[:w.window])
		feat := make([]int8, 40)
		for i, v := range raw {
			val := (int32(v)*256+333)/666 - 128
			feat[i] = int8(max(-128, min(127, val)))
		}
		w.det.ProcessFeatures([][]int8{feat})
		w.buf = w.buf[w.step:]
	}
	return w.det.SlidingAverage()
}

// wakeJudge decides when a score is a detection: at the cutoff, then quiet for
// a moment so one utterance is one detection.
type wakeJudge struct {
	cutoff float64
	until  time.Time
}

func (j *wakeJudge) fire(score float64, now time.Time) bool {
	if now.Before(j.until) || score < j.cutoff {
		return false
	}
	j.until = now.Add(wakeHold)
	return true
}

// runWake listens until ctx ends. The models are only run while the wake word
// is on, the microphones are not cut, and no turn is already running.
func (f *Feature) runWake(ctx context.Context, p *core.PTT) {
	s := loadWakeSettings()
	wakeOff.Store(s.Off)
	m, err := findWakeModel(s.Model)
	if err != nil {
		slog.Warn("yzrs wake unavailable", "err", err)
		return
	}
	f.mu.Lock()
	f.wakeWord = m.Phrase
	f.mu.Unlock()
	var cut atomic.Bool
	if muted, err := mute.Get().Muted(); err == nil {
		cut.Store(muted)
	}
	unhook := mute.Get().Changed.Listen(func(on bool) { cut.Store(on) })
	defer unhook()
	frames, unlisten := mic.Get().Listen("yzrs-wake")
	defer unlisten()
	slog.Info("yzrs wake listening", "id", m.ID, "phrase", m.Phrase, "cutoff", s.Cutoff, "on", !s.Off)
	var scorer *wakeScorer
	judge := wakeJudge{cutoff: s.Cutoff}
	for {
		select {
		case <-ctx.Done():
			return
		case frame, ok := <-frames:
			if !ok {
				return
			}
			// Off, muted or busy: nothing is scored, and the model starts cold
			// afterwards rather than with audio from before.
			if wakeOff.Load() || cut.Load() || p.View().Phase != "IDLE" {
				scorer = nil
				continue
			}
			if scorer == nil {
				if scorer, err = newWakeScorer(m); err != nil {
					slog.Warn("yzrs wake model failed", "err", err)
					return
				}
			}
			score := scorer.feed(frame)
			if !judge.fire(score, time.Now()) {
				continue
			}
			sent := p.Wake(score)
			slog.Info("yzrs wake detected", "id", m.ID, "score", fmt.Sprintf("%.2f", score), "sent", sent)
		}
	}
}
