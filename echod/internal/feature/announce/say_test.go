package announce

import (
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

func TestTextAnnouncementSpeaksThroughSayWords(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	oldChime, oldPlay, oldSay := chimeAnnounce, playVoiceClip, sayWords
	t.Cleanup(func() { chimeAnnounce, playVoiceClip, sayWords = oldChime, oldPlay, oldSay })

	chimeAnnounce = func(*speaker.Player) {}
	var clips int
	playVoiceClip = func(*speaker.Player, []int16) { clips++ }

	said := make(chan string, 2)
	SetSay(func(s string) { said <- s })

	f := &Feature{}
	// Plain text with no Voice clip speaks the text after the chime.
	f.sound(Message{From: "Kitchen", Text: "The washing is done"})
	select {
	case got := <-said:
		if got != "The washing is done" {
			t.Fatalf("said %q, want %q", got, "The washing is done")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("plain-text announcement did not call sayWords")
	}

	// A recorded voice clip plays its own audio and never asks Home Assistant for TTS.
	f.sound(Message{From: "Kitchen", Text: "Transcript", Voice: []int16{0, 100, -100}})
	if clips != 1 {
		t.Fatalf("clips played = %d, want 1", clips)
	}
	select {
	case got := <-said:
		t.Fatalf("voice announcement unexpectedly called sayWords(%q)", got)
	default:
	}
}
