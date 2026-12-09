package streaming

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/locale"
)

const spotifyRefusedWarn = "streaming: Spotify refused this player the key to play the track; Spotify Connect can't play here, see docs/setup.md section 5"

func resetSpotifyRefusal(t *testing.T) {
	t.Helper()
	spotifyRefusal.mu.Lock()
	wasAt, wasWarned, wasNoted := spotifyRefusal.at, spotifyRefusal.warned, spotifyRefusal.noted
	spotifyRefusal.at, spotifyRefusal.warned, spotifyRefusal.noted = time.Time{}, false, time.Time{}
	spotifyRefusal.mu.Unlock()
	wasShow := showSpotifyNote
	t.Cleanup(func() {
		spotifyRefusal.mu.Lock()
		spotifyRefusal.at, spotifyRefusal.warned, spotifyRefusal.noted = wasAt, wasWarned, wasNoted
		spotifyRefusal.mu.Unlock()
		showSpotifyNote = wasShow
	})
}

// Feeding librespot's audio key refusal lines through logLines records the time, logs the refusal
// warning once per run, and puts up one screen note on devices with a screen (none on a Dot).
func TestSpotifyRefusedOnAudioKeyError(t *testing.T) {
	resetSpotifyRefusal(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	buf := captureWarn(t)

	type noteCall struct{ title, message string }
	notes := make(chan noteCall, 4)
	var noteCount atomic.Int32
	showSpotifyNote = func(title, message string) {
		noteCount.Add(1)
		notes <- noteCall{title, message}
	}

	l := &logLines{name: "librespot", keep: librespotWorthLogging, see: librespotLine}
	sample := "[2026-12-08T11:50:47Z ERROR librespot_core::audio_key] error audio key 0 1\n" +
		"[..WARN  librespot_playback::player] Unable to load key, continuing without decryption: Service unavailable { audio key error }\n"
	if _, err := l.Write([]byte(sample)); err != nil {
		t.Fatal(err)
	}

	if SpotifyRefusedAt().IsZero() {
		t.Fatal("SpotifyRefusedAt is zero after audio key errors")
	}
	if n := strings.Count(buf.String(), spotifyRefusedWarn); n != 1 {
		t.Errorf("refusal warning logged %d times, want 1:\n%s", n, buf.String())
	}
	if home.HasScreen() {
		select {
		case got := <-notes:
			want := locale.Text("", "spotify_refused")
			if got.title != "Spotify" || got.message != want {
				t.Errorf("note = (%q, %q), want (%q, %q)", got.title, got.message, "Spotify", want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for the Spotify refusal screen note")
		}
		time.Sleep(50 * time.Millisecond)
		if n := noteCount.Load(); n != 1 {
			t.Errorf("screen note shown %d times, want 1", n)
		}
	} else {
		time.Sleep(50 * time.Millisecond)
		if n := noteCount.Load(); n != 0 {
			t.Errorf("Dot showed %d screen notes, want 0", n)
		}
	}
}

// The second audio key message on its own triggers refusal detection too; restarting librespot lets
// the warning log once more, while the screen note stays limited to once every six hours.
func TestSpotifyRefusedResetAndNoteThrottle(t *testing.T) {
	resetSpotifyRefusal(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	buf := captureWarn(t)

	notes := make(chan struct{}, 4)
	var noteCount atomic.Int32
	showSpotifyNote = func(string, string) {
		noteCount.Add(1)
		notes <- struct{}{}
	}

	l := &logLines{name: "librespot", keep: librespotWorthLogging, see: librespotLine}
	line := "[..WARN  librespot_playback::player] Unable to load key, continuing without decryption: Service unavailable { audio key error }"
	if !librespotWorthLogging(line) {
		t.Fatal("librespotWorthLogging dropped the audio key warning line")
	}

	at := time.Date(2026, 12, 8, 11, 50, 47, 0, time.UTC)
	l.log(line, at)
	if !SpotifyRefusedAt().Equal(at) {
		t.Fatalf("SpotifyRefusedAt = %v, want %v", SpotifyRefusedAt(), at)
	}
	if home.HasScreen() {
		select {
		case <-notes:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for the first screen note")
		}
	}

	// A librespot restart resets the per-run warning, but not the six-hour screen note cooldown.
	spotifyRefusedReset()
	later := at.Add(5 * time.Hour)
	l.log(line, later)
	if !SpotifyRefusedAt().Equal(later) {
		t.Fatalf("SpotifyRefusedAt = %v, want %v", SpotifyRefusedAt(), later)
	}
	if n := strings.Count(buf.String(), spotifyRefusedWarn); n != 2 {
		t.Errorf("after restart, refusal warning logged %d times, want 2:\n%s", n, buf.String())
	}
	time.Sleep(50 * time.Millisecond)
	wantNotes := int32(0)
	if home.HasScreen() {
		wantNotes = 1
	}
	if n := noteCount.Load(); n != wantNotes {
		t.Errorf("within 6 hours, screen note shown %d times, want %d", n, wantNotes)
	}

	// After six hours, a device with a screen shows the note again.
	afterSix := at.Add(6 * time.Hour)
	l.log(line, afterSix)
	if home.HasScreen() {
		select {
		case <-notes:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for the second screen note after 6 hours")
		}
		if n := noteCount.Load(); n != 2 {
			t.Errorf("after 6 hours, screen note shown %d times, want 2", n)
		}
	} else {
		time.Sleep(50 * time.Millisecond)
		if n := noteCount.Load(); n != 0 {
			t.Errorf("Dot showed %d screen notes, want 0", n)
		}
	}
}

// An unrelated librespot warning does not record a Spotify refusal, log the refusal warning, or put
// up a screen note.
func TestSpotifyUnrelatedWarnDoesNotTriggerRefusal(t *testing.T) {
	resetSpotifyRefusal(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	buf := captureWarn(t)

	var noteCount atomic.Int32
	showSpotifyNote = func(string, string) { noteCount.Add(1) }

	l := &logLines{name: "librespot", keep: librespotWorthLogging, see: librespotLine}
	if _, err := l.Write([]byte("[2026-12-08T11:50:47Z WARN  librespot_playback::player] Track not available\n")); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)

	if !SpotifyRefusedAt().IsZero() {
		t.Errorf("SpotifyRefusedAt = %v, want zero", SpotifyRefusedAt())
	}
	if strings.Contains(buf.String(), spotifyRefusedWarn) {
		t.Errorf("unrelated warning triggered refusal warning:\n%s", buf.String())
	}
	if n := noteCount.Load(); n != 0 {
		t.Errorf("unrelated warning showed %d screen notes, want 0", n)
	}
}
