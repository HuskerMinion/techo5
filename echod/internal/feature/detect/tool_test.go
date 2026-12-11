package detect

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// A model the daemon would refuse is refused by the tools too, with the reason, rather than run and
// scoring nothing (#768).
func TestNewDetectorRefusesWhatTheDaemonWould(t *testing.T) {
	path := filepath.Join(t.TempDir(), "broken.tflite")
	if err := os.WriteFile(path, []byte("not a model at all"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The engine itself loads a good model; only the daemon's check sees the file named as the model's.
	good := filepath.Join("..", "..", "..", "third_party", "microwakeword", "testdata", "okay_nabu.tflite")
	m := wake.Model{Path: path}
	m.Config.ModelPath, m.Config.ProbabilityCutoff, m.Config.SlidingWindowSize = good, 0.9, 5
	if _, err := NewDetector(m, 0.9); err == nil {
		t.Fatal("a model the daemon's check refuses was loaded for a tool")
	}
	m.Path = good
	if _, err := NewDetector(m, 0.9); err != nil {
		t.Fatalf("a good model: %v", err)
	}
}

// An openWakeWord model is refused by its name and its engine, before the microWakeWord check gets to
// say something about its input's shape.
func TestNewDetectorNamesAnOpenWakeWordModel(t *testing.T) {
	m := wake.Model{ID: "glados", Phrase: "GLaDOS", Kind: wake.KindOpenWakeWord,
		Path: filepath.Join(t.TempDir(), "glados.tflite")}
	_, err := NewDetector(m, 0.85)
	if err == nil {
		t.Fatal("an openWakeWord model was loaded as a microWakeWord one")
	}
	for _, want := range []string{"glados", "GLaDOS", "an openWakeWord model", "microWakeWord models only"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("the refusal %q does not say %q", err, want)
		}
	}
}

// The detector fires at the cutoff it was made with, on both front ends: the word's own clip crosses
// 0.85 and a cutoff no score reaches never fires, where a model's own (none) fired on every frame.
func TestDetectorFiresAtItsCutoff(t *testing.T) {
	dir := filepath.Join("..", "..", "..", "third_party", "microwakeword", "testdata")
	raw, err := os.ReadFile(filepath.Join(dir, "hey_jarvis.wav"))
	if err != nil {
		t.Fatal(err)
	}
	raw = raw[78:] // past the header and its LIST chunk
	samples := make([]int16, len(raw)/2)
	for i := range samples {
		samples[i] = int16(binary.LittleEndian.Uint16(raw[i*2:]))
	}

	m := wake.Model{ID: "hey_jarvis", Kind: wake.KindMicroWakeWord, Path: filepath.Join(dir, "hey_jarvis.tflite")}
	m.Config.ModelPath, m.Config.SlidingWindowSize, m.Config.FeaturesStepMs = m.Path, 5, 10

	was := ExactFrontEnd
	defer func() { ExactFrontEnd = was }()
	for _, exact := range []bool{false, true} {
		ExactFrontEnd = exact
		for cutoff, want := range map[float64]bool{0.85: true, 1.1: false} {
			det, err := NewDetector(m, cutoff)
			if err != nil {
				t.Fatal(err)
			}
			fired, frames, over := false, 0, 0
			for off := 0; off+320 <= len(samples); off += 320 {
				frames++
				if det.ProcessAudio(samples[off : off+320]) {
					fired = true
					over++
					if s := det.SlidingAverage(); s < cutoff {
						t.Errorf("exact %v, cutoff %v: fired at a score of %v", exact, cutoff, s)
					}
				}
			}
			if fired != want {
				t.Errorf("exact %v, cutoff %v: fired %v, want %v", exact, cutoff, fired, want)
			}
			if over == frames {
				t.Errorf("exact %v, cutoff %v: fired on every one of %d frames", exact, cutoff, frames)
			}
		}
	}
}
