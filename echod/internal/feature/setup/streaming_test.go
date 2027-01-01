package setup

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/streaming"
)

// The streaming card shows the Spotify Connect refusal note right under the Spotify checkbox when
// Spotify Connect is on and Spotify refused an audio key within the last 24 hours, and leaves it out
// when no refusal was recorded, when the refusal is older than 24 hours, or when Spotify Connect is off.
func TestStreamingSectionSpotifyRefusedNote(t *testing.T) {
	if !streaming.Here {
		t.Skip("this device does not offer Spotify Connect")
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Streaming().Spotify(true); err != nil {
		t.Fatal(err)
	}

	want := `<p class="note bad">` + tr("web_streaming_spotify_refused") + `</p>`

	t.Cleanup(streaming.SetSpotifyRefusedAtForTests(time.Time{}))
	s := drawn(func(w *httptest.ResponseRecorder) { streamingSection(w, "tok") })
	if strings.Contains(s, want) {
		t.Errorf("refusal note shown when SpotifyRefusedAt is zero:\n%s", s)
	}

	streaming.SetSpotifyRefusedAtForTests(time.Now().Add(-time.Hour))
	s = drawn(func(w *httptest.ResponseRecorder) { streamingSection(w, "tok") })
	if !strings.Contains(s, want) {
		t.Errorf("refusal note missing when SpotifyRefusedAt is recent:\n%s", s)
	}
	spotifyBox := strings.Index(s, `name="spotify"`)
	noteAt := strings.Index(s, want)
	choicesAt := strings.Index(s, `<div class="spotifyonly">`)
	if spotifyBox < 0 || noteAt < spotifyBox || (choicesAt >= 0 && noteAt > choicesAt) {
		t.Errorf("refusal note is not right under the Spotify checkbox:\n%s", s)
	}

	streaming.SetSpotifyRefusedAtForTests(time.Now().Add(-25 * time.Hour))
	s = drawn(func(w *httptest.ResponseRecorder) { streamingSection(w, "tok") })
	if strings.Contains(s, want) {
		t.Errorf("refusal note shown when SpotifyRefusedAt is older than 24 hours:\n%s", s)
	}

	streaming.SetSpotifyRefusedAtForTests(time.Now().Add(-time.Hour))
	if err := config.Set().Streaming().Spotify(false); err != nil {
		t.Fatal(err)
	}
	s = drawn(func(w *httptest.ResponseRecorder) { streamingSection(w, "tok") })
	if strings.Contains(s, want) {
		t.Errorf("refusal note shown when Spotify Connect is off:\n%s", s)
	}
}
