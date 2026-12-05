package jarvisv6

import (
	"os"
	"testing"
)

func TestFrontendMatchesAndroidTaps(t *testing.T) {
	if err := checkFrontend(); err != nil {
		t.Fatal(err)
	}
}

func TestHistoryIsCausalAndBounded(t *testing.T) {
	h := newPCMHistory()
	for block := 0; block < 30; block++ {
		pcm := make([]int16, 1280)
		for i := range pcm {
			pcm[i] = int16(block)
		}
		h.append(pcm)
	}
	end := h.samples - 640
	window, err := h.read(end)
	if err != nil {
		t.Fatal(err)
	}
	if len(window) != historySamples || window[len(window)-1] != 29 {
		t.Fatal("latest sample missing")
	}
	if _, err := h.read(h.samples + 1); err == nil {
		t.Fatal("future audio accepted")
	}
	if _, err := h.read(end - historyBlock - 1); err == nil {
		t.Fatal("stale audio accepted")
	}
}

func TestV6ModelSelfChecks(t *testing.T) {
	dir := os.Getenv("JARVIS_V6_MODEL_DIR")
	if dir == "" {
		t.Skip("private V6 models not supplied")
	}
	detector, err := New(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Run several synthetic frames through the complete streaming pipeline.
	for i := 0; i < 100; i++ {
		frame := make([]int16, 320)
		if _, _, _, err := detector.Process(frame); err != nil {
			t.Fatal(err)
		}
	}
}
