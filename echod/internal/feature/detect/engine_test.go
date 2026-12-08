package detect

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/mic"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

type fakeBackend struct {
	scores map[string]float64
}

func (b *fakeBackend) load(wake.Model) error                   { return nil }
func (b *fakeBackend) unload(id string)                        { delete(b.scores, id) }
func (b *fakeBackend) feed([]int16) (map[string]float64, bool) { return b.scores, true }
func (b *fakeBackend) failed() []string                        { return nil }
func (b *fakeBackend) close()                                  {}

// Detection reports the score and cutoff in force when the slot crossed its threshold, even if a
// higher score arrives or the slot's threshold shifts during Hold.
func TestEngineDetectionKeepsCrossingValues(t *testing.T) {
	fb := &fakeBackend{scores: map[string]float64{}}
	wasBuild := build
	build = func(wake.Kind) (backend, error) { return fb, nil }
	t.Cleanup(func() { build = wasBuild })

	e := New(2, mic.New())
	t.Cleanup(func() { _ = e.Close() })
	if err := e.Use(0, wake.Model{ID: "okay_nabu", Phrase: "okay nabu", Kind: wake.KindMicroWakeWord}); err != nil {
		t.Fatal(err)
	}

	cutoff := 0.85
	e.Threshold = func(int) float64 { return cutoff }

	if p, c := e.Detection(0); p != 0 || c != 0 {
		t.Fatalf("before crossing: got (%v, %v), want (0, 0)", p, c)
	}

	frame := make([]int16, mic.FrameSamples)
	fb.scores["okay_nabu"] = 0.88
	e.score(frame, e.source)

	if p, c := e.Detection(0); p != 0.88 || c != 0.85 {
		t.Fatalf("at crossing: got (%v, %v), want (0.88, 0.85)", p, c)
	}

	// During Hold, the utterance peaks higher and playback lowers the slot's threshold: Detection
	// must keep the crossing score and cutoff.
	cutoff = 0.72
	fb.scores["okay_nabu"] = 0.97
	e.score(frame, e.source)

	if p, c := e.Detection(0); p != 0.88 || c != 0.85 {
		t.Fatalf("during hold: got (%v, %v), want (0.88, 0.85)", p, c)
	}

	for _, slot := range []int{-1, 1, 2} {
		if p, c := e.Detection(slot); p != 0 || c != 0 {
			t.Errorf("slot %d: got (%v, %v), want (0, 0)", slot, p, c)
		}
	}
}
