package detect

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/feature/detect/assets"
	"github.com/HuskerMinion/techo5/echod/internal/lib/wake"
)

// The reply is scored on the word that listens, in a model of its own, and what cannot be scored counts
// as nothing said, so the reply is turned down as it was before (#1219).
func TestOwnStopScoresTheListeningWord(t *testing.T) {
	path, err := assets.Stop(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m := wake.Model{ID: "stop", Phrase: assets.StopPhrase, Kind: wake.KindMicroWakeWord, Path: path}
	m.Config.ModelPath = path
	m.Config.SlidingWindowSize = assets.StopWindowSize
	m.Config.FeaturesStepMs = assets.StopFeatureStep

	silence := make([]int16, 40000)
	if peak, err := scoreClip(m, silence); err != nil || peak >= ringStopFloor {
		t.Fatalf("silence scored %v, %v", peak, err)
	}

	missing := m
	missing.Path, missing.Config.ModelPath = path+".gone", path+".gone"
	if _, err := scoreClip(missing, silence); err == nil {
		t.Fatal("a model that is not there scored")
	}

	oww := m
	oww.Kind = wake.KindOpenWakeWord
	for name, s := range map[string]slot{
		"nothing loaded": {}, "openWakeWord": {model: oww, loaded: true}, "missing": {model: missing, loaded: true},
	} {
		e := &Engine{slots: make([]slot, StopSlot+1)}
		e.slots[StopSlot] = s
		if got := ownStop(e, silence); got != 0 {
			t.Errorf("%s: scored %v", name, got)
		}
	}
}
