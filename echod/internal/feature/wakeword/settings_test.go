package wakeword

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// Quiet hours take the tone away. It is the same answer the turn asks for the microphone's history
// and for the hold it keeps out of the tone, so a quiet hour is also what makes a turn send the audio
// somebody spoke on the way out of the wake word.
func TestQuietHoursTakeTheToneAway(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))

	if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
		t.Fatal(err)
	}
	if !Tones(0, false) || !Tones(0, true) {
		t.Fatal("a slot with a tone set makes no sound outside quiet hours")
	}

	// An hour either side of now, so the window covers the current hour whatever minute it is and the
	// test cannot be caught by the clock turning over mid-run. Half the time it crosses midnight, which
	// is the case worth getting right.
	h := time.Now().Hour()
	window := fmt.Sprintf("%d-%d", (h+23)%24, (h+2)%24)
	if err := config.Set().Speaker().QuietHours(window); err != nil {
		t.Fatal(err)
	}
	if Tones(0, false) {
		t.Errorf("quiet hours (%s) left the wake tone in place", window)
	}

	// And back outside them.
	if err := config.Set().Speaker().QuietHours(""); err != nil {
		t.Fatal(err)
	}
	if !Tones(0, false) {
		t.Error("the wake tone did not come back after quiet hours")
	}

	// A slot set to no tone is silent at any hour.
	if err := config.Set().Wake(0).Tone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	if Tones(0, false) {
		t.Error("a slot set to no tone made a sound")
	}
}

// A follow-up can have a tone of its own: silent, where the wake word's tone is worth having and one
// that plays over the first words of an answer is not, or a different one, which is the thing a
// switch could not say.
func TestAFollowUpCanHaveAToneOfItsOwn(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))

	if err := config.Set().Wake(0).Tone(config.ToneChirp); err != nil {
		t.Fatal(err)
	}

	// Nobody has chosen, which is where a device saved before this existed is: a follow-up sounds like
	// the wake word that started the conversation.
	wake := ChimeLength(0, false)
	if !Tones(0, true) {
		t.Fatal("a follow-up does not chime by default")
	}
	if d := ChimeLength(0, true); d != wake {
		t.Errorf("a follow-up with no tone of its own lasted %s, the wake word's %s", d, wake)
	}

	// Silent on its own, without taking the wake word's tone with it.
	if err := config.Set().Wake(0).FollowUpTone(config.ToneNone); err != nil {
		t.Fatal(err)
	}
	if !Tones(0, false) {
		t.Error("silencing the follow-up took the wake word's tone with it")
	}
	if Tones(0, true) {
		t.Error("the follow-up still chimes with its tone set to none")
	}
	// Silent means there is nothing to hold the microphone back for, which is how the turn gets the
	// audio from the instant the reply ended.
	if d := ChimeLength(0, true); d != 0 {
		t.Errorf("a silent follow-up would hold the microphone back for %s", d)
	}

	// And a tone of its own, which is neither the wake word's nor silence.
	if err := config.Set().Wake(0).FollowUpTone(config.ToneDing); err != nil {
		t.Fatal(err)
	}
	if !Tones(0, true) {
		t.Error("a follow-up with a tone of its own makes no sound")
	}
	want := speaker.Length(speaker.WakeTone(config.ToneDing))
	if d := ChimeLength(0, true); d != want {
		t.Errorf("the follow-up lasted %s, want the Ding's %s", d, want)
	}
}

func TestHomeAssistantThresholdsAndEntities(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	if err := config.Set().Wake(0).ID("home_assistant"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("computer"); err != nil {
		t.Fatal(err)
	}

	if got := Threshold(0); got != config.HomeAssistantDefaultThreshold {
		t.Errorf("Threshold(0) = %v, want %v", got, config.HomeAssistantDefaultThreshold)
	}
	if got := PlayingThreshold(0); got != config.HomeAssistantDefaultPlayingThreshold {
		t.Errorf("PlayingThreshold(0) = %v, want %v", got, config.HomeAssistantDefaultPlayingThreshold)
	}
	if got := Threshold(1); got != config.DefaultThreshold {
		t.Errorf("Threshold(1) = %v, want %v", got, config.DefaultThreshold)
	}
	if got := PlayingThreshold(1); got != 0.75 {
		t.Errorf("PlayingThreshold(1) = %v, want 0.75", got)
	}

	w := Get()
	w.Restore(config.Get())
	if got := w.slots[0].threshold.Get(); got != float32(0.75) {
		t.Errorf("slot 0 threshold entity = %v, want 0.75", got)
	}
	if got := w.slots[0].playingThreshold.Get(); got != float32(0.70) {
		t.Errorf("slot 0 playing threshold entity = %v, want 0.70", got)
	}
	if got := w.slots[1].threshold.Get(); got != float32(0.85) {
		t.Errorf("slot 1 threshold entity = %v, want 0.85", got)
	}
	if got := w.slots[1].playingThreshold.Get(); got != float32(0.75) {
		t.Errorf("slot 1 playing threshold entity = %v, want 0.75", got)
	}

	if err := config.Set().Wake(0).ID("marvin"); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Wake(1).ID("home_assistant"); err != nil {
		t.Fatal(err)
	}
	w.SyncThresholds()
	if got := w.slots[0].threshold.Get(); got != float32(0.85) {
		t.Errorf("slot 0 switched to marvin = %v, want 0.85", got)
	}
	if got := w.slots[0].playingThreshold.Get(); got != float32(0.75) {
		t.Errorf("slot 0 playing switched to marvin = %v, want 0.75", got)
	}
	if got := w.slots[1].threshold.Get(); got != float32(0.75) {
		t.Errorf("slot 1 switched to home_assistant = %v, want 0.75", got)
	}
	if got := w.slots[1].playingThreshold.Get(); got != float32(0.70) {
		t.Errorf("slot 1 playing switched to home_assistant = %v, want 0.70", got)
	}

	w.SetThreshold(1, 0.85)
	if !config.Get().Wake.Slot(1).ThresholdChosen {
		t.Fatal("SetThreshold(1, 0.85) did not mark ThresholdChosen")
	}
	if got := float32(Threshold(1)); got != float32(0.85) {
		t.Errorf("slot 1 explicit 0.85 = %v, want 0.85", got)
	}
}

// The threshold for room sound is shown as the normal one until it is set, through a change of the
// normal threshold and a change of wake word, and stays where it was put afterwards.
func TestTheRoomSoundThresholdIsShownFollowingTheNormalOneUntilSet(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	w := Get()
	w.Restore(config.Get())
	room := func(slot int) float32 { return w.slots[slot].roomThreshold.Get() }

	if got := room(0); got != float32(config.DefaultThreshold) {
		t.Fatalf("never set: entity shows %v, want the normal %v", got, config.DefaultThreshold)
	}
	w.slots[0].threshold.OnCommand(0.9)
	if got := room(0); got != float32(0.9) {
		t.Errorf("normal threshold moved to 0.9: entity shows %v", got)
	}
	if err := config.Set().Wake(1).ID("home_assistant"); err != nil {
		t.Fatal(err)
	}
	w.SyncThresholds()
	if got := room(1); got != float32(config.HomeAssistantDefaultThreshold) {
		t.Errorf("slot 1 switched to home_assistant: entity shows %v, want %v", got, config.HomeAssistantDefaultThreshold)
	}

	w.slots[0].roomThreshold.OnCommand(0.95)
	if got := RoomThreshold(0); float32(got) != float32(0.95) {
		t.Fatalf("RoomThreshold(0) = %v, want 0.95", got)
	}
	if got := float32(Threshold(0)); got != float32(0.9) {
		t.Errorf("setting it moved the normal threshold to %v", got)
	}
	w.slots[0].threshold.OnCommand(0.8)
	w.SyncThresholds()
	if got := room(0); got != float32(0.95) {
		t.Errorf("set to 0.95, then the normal threshold moved: entity shows %v", got)
	}
	if got := RoomThreshold(1); got != config.HomeAssistantDefaultThreshold {
		t.Errorf("slot 0's value reached slot 1: %v", got)
	}
}
