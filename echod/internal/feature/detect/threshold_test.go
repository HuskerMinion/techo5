package detect

import (
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/wakeword"
)

// The stop word keeps its existing fixed allowance over a ring, a reply or an announcement.
//
// While the canceller runs, what reaches the detector is the residual and the word scores lower, so
// every slot's threshold drops by playingSlack. The stop word used to return before that adjustment
// was applied, which made the one word whose job is to interrupt a sound the only word judged with
// no allowance for the sound — and it is the one word always said over a playing speaker.
func TestTheStopWordGetsTheSlackTheOtherSlotsGet(t *testing.T) {
	base := func(int) float64 { return 0.8 }
	const stop = 0.7

	quiet := thresholdFor(StopSlot, base, stop, false)
	if quiet != stop {
		t.Errorf("stop threshold in a quiet room is %v, want the configured %v", quiet, stop)
	}

	playing := thresholdFor(StopSlot, base, stop, true)
	if want := stop - playingSlack; playing != want {
		t.Errorf("stop threshold while the canceller runs is %v, want %v", playing, want)
	}

	// Before an explicit override, the wake word retains the same allowance.
	other := base(0) - thresholdFor(0, base, stop, true)
	if got := stop - playing; got != other {
		t.Errorf("the stop word drops by %v while slot 0 drops by %v; they should match", got, other)
	}
}

// The command words are judged at their own thresholds with or without the canceller: they are only
// listened for over music, and act with no turn after them to show a mistake.
func TestTheCommandWordsGetNoSlack(t *testing.T) {
	base := func(slot int) float64 {
		if isCommandSlot(slot) {
			return 0.9
		}
		return 0.8
	}
	for _, slot := range []int{CommandSlot, VolumeUpSlot, NextSongSlot} {
		for _, canceling := range []bool{false, true} {
			for _, onCall := range []bool{false, true} {
				slack := slackFor(slot, canceling, onCall, false, false)
				if got := thresholdFor(slot, base, 0.7, slack); got != 0.9 {
					t.Errorf("slot %d canceling=%v onCall=%v: judged at %v, want its own 0.9", slot, canceling, onCall, got)
				}
			}
		}
	}
	if got, want := thresholdFor(0, base, 0.7, slackFor(0, true, false, false, false)), base(0)-playingSlack; got != want {
		t.Errorf("the wake word is judged at %v, want %v with the slack", got, want)
	}
}

// The legacy slack never drags a threshold below the floor, however low it was configured.
func TestTheSlackStopsAtTheFloor(t *testing.T) {
	base := func(int) float64 { return 0.52 }

	if got := thresholdFor(StopSlot, base, 0.52, true); got != slackFloor {
		t.Errorf("a stop threshold of 0.52 with slack is %v, want the floor %v", got, slackFloor)
	}
	if got := thresholdFor(0, base, 0.7, true); got != slackFloor {
		t.Errorf("a wake threshold of 0.52 with slack is %v, want the floor %v", got, slackFloor)
	}
}

func TestWakeThresholdOverrideOnlyAppliesDuringPlayback(t *testing.T) {
	base := func(int) float64 { return 0.85 }
	playing := func(slot int) float64 {
		if slot == 1 {
			return 0.97
		}
		return 0.92
	}
	if got := thresholdWithPlayback(0, base, 0.7, false, playing); got != 0.85 {
		t.Fatalf("quiet threshold = %v, want 0.85", got)
	}
	if got := thresholdWithPlayback(0, base, 0.7, true, playing); got != 0.92 {
		t.Fatalf("playing threshold = %v, want 0.92", got)
	}
	if got := thresholdWithPlayback(1, base, 0.7, true, playing); got != 0.97 {
		t.Fatalf("second assistant playing threshold = %v, want 0.97", got)
	}
	if got := thresholdWithPlayback(StopSlot, base, 0.7, true, playing); got != 0.7-playingSlack {
		t.Fatalf("stop word threshold = %v, want legacy slack", got)
	}
}

func TestHomeAssistantDefaultCutoffsInBothSlots(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	for _, slot := range []int{0, 1} {
		if err := config.Set().Wake(slot).ID("home_assistant"); err != nil {
			t.Fatal(err)
		}
	}
	base := func(slot int) float64 {
		if slot == HangupSlot {
			return config.Get().Wake.Hangup.ThresholdAt()
		}
		return wakeword.Threshold(slot)
	}
	for _, slot := range []int{0, 1} {
		if got := thresholdWithPlayback(slot, base, config.DefaultStopThreshold, false, wakeword.PlayingThreshold); got != config.HomeAssistantDefaultThreshold {
			t.Errorf("slot %d home_assistant quiet = %v, want %v", slot, got, config.HomeAssistantDefaultThreshold)
		}
		if got := thresholdWithPlayback(slot, base, config.DefaultStopThreshold, true, wakeword.PlayingThreshold); got != config.HomeAssistantDefaultPlayingThreshold {
			t.Errorf("slot %d home_assistant playing = %v, want %v", slot, got, config.HomeAssistantDefaultPlayingThreshold)
		}
	}
	if err := config.Set().Wake(0).ID("computer"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("marvin"); err != nil {
		t.Fatal(err)
	}
	for _, slot := range []int{0, 1} {
		if got := thresholdWithPlayback(slot, base, config.DefaultStopThreshold, false, wakeword.PlayingThreshold); got != config.DefaultThreshold {
			t.Errorf("slot %d switched quiet = %v, want %v", slot, got, config.DefaultThreshold)
		}
		if got := thresholdWithPlayback(slot, base, config.DefaultStopThreshold, true, wakeword.PlayingThreshold); got != 0.75 {
			t.Errorf("slot %d switched playing = %v, want 0.75", slot, got)
		}
	}
	if err := config.Set().Hangup().ID("home_assistant"); err != nil {
		t.Fatal(err)
	}
	if got := thresholdWithPlayback(HangupSlot, base, config.DefaultStopThreshold, false, wakeword.PlayingThreshold); got != config.HomeAssistantDefaultThreshold {
		t.Errorf("hangup home_assistant quiet = %v, want %v", got, config.HomeAssistantDefaultThreshold)
	}
}

// A slot that is not the stop word is judged against its own threshold, not the stop word's.
func TestTheSlotsKeepTheirOwnThresholds(t *testing.T) {
	base := func(slot int) float64 { return 0.6 + float64(slot)/100 }

	for _, slot := range []int{0, 1, 2} {
		if got, want := thresholdFor(slot, base, 0.7, false), base(slot); got != want {
			t.Errorf("slot %d judged at %v, want its own %v", slot, got, want)
		}
	}
}

// During a call with nothing ringing, the stop word and the hang-up word get no allowance for the
// speaker: the call keeps the canceller running even with the far end silent, so they would always be
// judged low, and each fires to end the call. A ring during a call keeps the allowance for the stop
// word, which has to be heard over it. Wake words keep it as before.
func TestNoSlackForEndingACall(t *testing.T) {
	for _, c := range []struct {
		name               string
		slot               int
		canceling, onCall  bool
		ringing, wantSlack bool
	}{
		{"stop word, no call", StopSlot, true, false, false, false},
		{"stop word over a ring, no call", StopSlot, true, false, true, true},
		{"stop word, on a call", StopSlot, true, true, false, false},
		{"stop word over a ring on a call", StopSlot, true, true, true, true},
		{"hang-up word, on a call", HangupSlot, true, true, false, false},
		{"hang-up word over a ring on a call", HangupSlot, true, true, true, false},
		{"wake word, on a call", 0, true, true, false, true},
		{"nothing playing", StopSlot, false, false, false, false},
	} {
		if got := slackFor(c.slot, c.canceling, c.onCall, c.ringing, false); got != c.wantSlack {
			t.Errorf("%s: slack %v, want %v", c.name, got, c.wantSlack)
		}
	}
}

// Over music alone the stop word is judged at its own threshold: it acts at once, and songs have it in them
// (techo5-dot#250). Over a ring, a reply or an announcement it keeps the allowance, and the wake words keep
// theirs over all of it.
func TestTheStopWordGetsNoSlackOverMusicAlone(t *testing.T) {
	for _, l := range []struct {
		name                               string
		slot                               int
		canceling, onCall, ringing, voiced bool
		want                               bool
	}{
		{"music", StopSlot, true, false, false, false, false},
		{"a ring", StopSlot, true, false, true, false, true},
		{"a reply", StopSlot, true, false, false, true, true},
		{"a reply, canceller off", StopSlot, false, false, false, true, false},
		{"a call", StopSlot, true, true, false, true, false},
		{"a ring during a call", StopSlot, true, true, true, false, true},
		{"the wake word over music", 0, true, false, false, false, true},
	} {
		if got := slackFor(l.slot, l.canceling, l.onCall, l.ringing, l.voiced); got != l.want {
			t.Errorf("%s: allowance %v, want %v", l.name, got, l.want)
		}
	}
}
