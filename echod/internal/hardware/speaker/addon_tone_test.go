package speaker

import (
	"slices"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/asp"
)

// Where words and alarms play flat (FlatAlerts), an add-on's peaking filters (sound.tone, #927) play
// flat too, and return once neither words nor a ring is playing.
func TestToneForFlattensAddonPeaksOnAlerts(t *testing.T) {
	peaks := [asp.MaxTonePeaks]asp.Peak{
		{FreqHz: 200, GainDB: -3, Q: 1.5},
		{FreqHz: 3000, GainDB: 4.5, Q: 2.0},
	}
	base := asp.Tone{Bass: 2, Treble: -1, Peaks: peaks}

	// Normal playback keeps Bass, Treble and the add-on's peaks.
	if got := toneFor(base, true, false, false, false); got != base {
		t.Errorf("normal playback: got %+v, want %+v", got, base)
	}
	// Words with FlatAlerts flatten Bass, Treble and the add-on's peaks, while Clearer speech still runs.
	gotWords := toneFor(base, true, true, false, true)
	if gotWords != (asp.Tone{Speech: asp.SpeechCut}) {
		t.Errorf("words with FlatAlerts: got %+v, want flat peaks with SpeechCut", gotWords)
	}
	// Alarms/timers ringing with FlatAlerts flatten Bass, Treble and the add-on's peaks.
	gotRing := toneFor(base, true, false, true, false)
	if gotRing != (asp.Tone{}) {
		t.Errorf("ringing with FlatAlerts: got %+v, want flat", gotRing)
	}
	// Tunings without FlatAlerts keep the add-on's peaks during words and rings.
	if got := toneFor(base, false, true, true, false); got != base {
		t.Errorf("without FlatAlerts: got %+v, want %+v", got, base)
	}
}

// SetAddonTone and SetTone stay independent: changing user Bass/Treble does not wipe an add-on's
// peaking filters, and clearing the add-on's filters leaves Bass/Treble alone.
func TestAddonToneIndependentOfUserTone(t *testing.T) {
	p := &Player{}
	peaks := []asp.Peak{
		{FreqHz: 120, GainDB: 3.5, Q: 1.0},
		{FreqHz: 4000, GainDB: -2.0, Q: 2.5},
	}
	p.SetTone(asp.Tone{Bass: 4, Treble: -3})
	p.SetAddonTone(peaks)

	if got := p.Tone(); got != (asp.Tone{Bass: 4, Treble: -3}) {
		t.Errorf("Tone after SetAddonTone: %+v", got)
	}
	if got := p.AddonTone(); !slices.Equal(got, peaks) {
		t.Errorf("AddonTone = %+v, want %+v", got, peaks)
	}

	// Updating user Bass/Treble leaves add-on peaks intact.
	p.SetTone(asp.Tone{Bass: -1, Treble: 2})
	if got := p.AddonTone(); !slices.Equal(got, peaks) {
		t.Errorf("AddonTone after SetTone = %+v, want %+v", got, peaks)
	}

	// Clearing add-on peaks leaves user Bass/Treble intact.
	p.SetAddonTone(nil)
	if got := p.AddonTone(); len(got) != 0 {
		t.Errorf("AddonTone after clear = %+v, want empty", got)
	}
	if got := p.Tone(); got != (asp.Tone{Bass: -1, Treble: 2}) {
		t.Errorf("Tone after clearing add-on peaks: %+v", got)
	}
}
