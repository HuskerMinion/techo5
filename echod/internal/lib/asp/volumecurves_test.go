package asp

import (
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// A made-up file in the unit's format, not a unit's values.
const testCurves = `<?xml version="1.0" encoding="utf-8"?>
<volume_curves>
<speaker>
<music curve="0,10,50,100"></music>
<tts curve="0,5,25,50"></tts>
</speaker>
<lineout>
<music curve="0,20,60,100"></music>
</lineout>
</volume_curves>
`

func writeCurves(t *testing.T, s string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "VolumeCurves.xml")
	if err := os.WriteFile(p, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestReadVolumeCurves(t *testing.T) {
	vc, err := ReadVolumeCurves(writeCurves(t, testCurves))
	if err != nil {
		t.Fatal(err)
	}
	if got := vc.SpeakerMusic(); len(got) != 4 || got[1] != 10 || got[3] != 100 {
		t.Errorf("speaker music %v", got)
	}
	if got := vc["lineout"]["music"]; len(got) != 4 || got[1] != 20 {
		t.Errorf("lineout music %v", got)
	}
}

func TestReadVolumeCurvesRefuses(t *testing.T) {
	for name, s := range map[string]string{
		"a level past 100":  strings.Replace(testCurves, "0,10,50,100", "0,10,50,101", 1),
		"a row cut short":   strings.Replace(testCurves, "0,5,25,50", "0,5,25", 1),
		"no curves at all":  `<volume_curves></volume_curves>`,
		"not a level":       strings.Replace(testCurves, "0,10,50,100", "0,ten,50,100", 1),
		"not the right XML": `<volume_curves>`,
	} {
		if _, err := ReadVolumeCurves(writeCurves(t, s)); err == nil {
			t.Errorf("%s: read without complaint", name)
		}
	}
}

// The model is silent at level 0 and unity at 100, rises with every level, by exactly half a decibel
// from the knee up, more steeply below it, and has no step at the knee.
func TestMixerDB(t *testing.T) {
	if _, mute := MixerDB(0); !mute {
		t.Error("level 0 is not silent")
	}
	if db, mute := MixerDB(100); mute || db != 0 {
		t.Errorf("level 100 at %g dB", db)
	}
	prev := math.Inf(-1)
	for v := 1; v <= 100; v++ {
		db, mute := MixerDB(v)
		if mute || db <= prev || db > 0 {
			t.Fatalf("level %d at %g dB after %g", v, db, prev)
		}
		switch rise := db - prev; {
		case v > mixerKnee && math.Abs(rise-0.5) > 1e-12:
			t.Errorf("level %d is %g dB above the one below, want 0.5", v, rise)
		case v > 1 && v < mixerKnee && rise <= 0.5:
			t.Errorf("level %d is only %g dB above the one below the knee", v, rise)
		}
		prev = db
	}
	below, _ := MixerDB(mixerKnee - 1)
	at, _ := MixerDB(mixerKnee)
	if step := at - below; step < 0.5 || step > 1 {
		t.Errorf("the knee is a step of %g dB", step)
	}
}
