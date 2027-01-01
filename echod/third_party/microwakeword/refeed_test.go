package microwakeword

import (
	"path/filepath"
	"testing"
)

// techo5: a detection used to return before the window it fired on was used up, so the next call read
// that window again: another feature frame from the same audio, and with a low cutoff another detection
// from it, without end. A detector that fires scores the audio exactly as one that never does.
func TestDetectionDoesNotRereadItsWindow(t *testing.T) {
	samples, err := loadTestWAV(filepath.Join(testdataDir(), "hey_jarvis.wav"))
	if err != nil {
		t.Fatal(err)
	}

	run := func(cutoff float64) (inferences int, score float64) {
		det, err := NewDetector(Config{
			ModelPath:         filepath.Join(testdataDir(), "hey_jarvis.tflite"),
			ProbabilityCutoff: cutoff,
			SlidingWindowSize: 5,
			FeaturesStepMs:    10,
		})
		if err != nil {
			t.Fatal(err)
		}
		det.OnInference = func(int, uint8, float64) { inferences++ }
		// One call takes all of it when nothing fires; after a detection the rest waits for the next.
		fired := det.ProcessAudio(samples)
		for calls := 0; fired; calls++ {
			if calls > len(samples) {
				t.Fatalf("cutoff %v: still detecting after %d calls with no new audio", cutoff, calls)
			}
			fired = det.ProcessAudio(nil)
		}
		return inferences, det.SlidingAverage()
	}

	quiet, quietScore := run(1.1) // never fires
	if quiet == 0 {
		t.Fatal("the clip ran no inference")
	}
	loud, loudScore := run(0) // fires on every inference once the window is full
	if loud != quiet || loudScore != quietScore {
		t.Errorf("a detector that fires ran %d inferences to a score of %v; one that never does ran %d to %v",
			loud, loudScore, quiet, quietScore)
	}
}
