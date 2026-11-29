//go:build linux

package btaudio

import (
	"testing"
	"time"

	"github.com/godbus/dbus/v5"

	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/lib/bluez"
)

// How far into its song a phone is: as it said, from the top for a new song, and otherwise run on
// from where it was at the speed it was going, then at the speed its status says.
func TestAPhonesSongRunsOnFromWhereItWas(t *testing.T) {
	at := time.Date(2026, 11, 28, 12, 0, 0, 0, time.UTC)
	africa := bluez.PlayerTrack{Title: "Africa", Artist: "Toto", Duration: 295 * time.Second, Status: "playing",
		Position: 12 * time.Second, PositionSaid: true}

	s := nextSong(phoneSong{}, africa, at)
	if s.pos != (media.Position{Title: "Africa", At: at, Pos: 12 * time.Second, Dur: 295 * time.Second, Rate: 1}) {
		t.Fatalf("said: %+v", s.pos)
	}
	paused := africa
	paused.Status, paused.PositionSaid, paused.Position = "paused", false, 0
	s = nextSong(s, paused, at.Add(10*time.Second))
	if s.pos.Pos != 22*time.Second || s.pos.Rate != 0 {
		t.Errorf("paused ten seconds on: %+v", s.pos)
	}
	if got := s.pos.Now(at.Add(time.Hour)); got != 22*time.Second {
		t.Errorf("paused, it moved on to %v", got)
	}
	rosanna := bluez.PlayerTrack{Title: "Rosanna", Artist: "Toto", Duration: 331 * time.Second, Status: "playing", Position: 90 * time.Second}
	s = nextSong(s, rosanna, at.Add(time.Minute))
	if s.pos.Pos != 0 || s.pos.Rate != 1 || s.title != "Rosanna" {
		t.Errorf("a new song: %+v", s)
	}
}

// A phone's song is shown only while the phone's track is the one playing, and Home Assistant is
// told only of a new song, not of a pause or a seek; with no song named the track is the phone's
// name alone.
func TestAPhonesSongIsShownWithItsTrack(t *testing.T) {
	var shown []phoneSong
	var placed []phoneSong
	receiving := ""
	oldShown, oldPos, oldRecv := songShown, songPosition, receivingNow
	songShown = func(_ string, s phoneSong) { shown = append(shown, s) }
	songPosition = func(s, _ phoneSong) { placed = append(placed, s) }
	receivingNow = func() string { return receiving }
	t.Cleanup(func() { songShown, songPosition, receivingNow = oldShown, oldPos, oldRecv })

	f := &Feature{}
	dev := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	item := media.BluetoothPrefix + "Redmi"
	song := bluez.PlayerTrack{Device: dev, Title: "Africa", Artist: "Toto", Status: "playing"}

	f.songChanged(song, item)
	if len(shown) != 0 {
		t.Fatalf("shown %+v with another track playing", shown)
	}
	receiving = media.BluetoothPrefix + "Pixel"
	f.songChanged(song, item)
	if len(shown) != 0 {
		t.Fatalf("shown %+v with another phone's track playing", shown)
	}

	receiving = item
	song.Status = "paused"
	f.songChanged(song, item) // kept from before: the same song, so not told again
	if len(shown) != 0 {
		t.Errorf("a pause told Home Assistant: %+v", shown)
	}
	song.Title = "Rosanna"
	f.songChanged(song, item)
	if len(shown) != 1 || shown[0].title != "Rosanna" || shown[0].artist != "Toto" {
		t.Errorf("a new song was shown as %+v", shown)
	}
	if len(placed) != 2 {
		t.Errorf("the position was given %d times, want each change while it plays", len(placed))
	}
	f.songChanged(bluez.PlayerTrack{Device: dev}, item)
	if len(shown) != 2 || !shown[1].named(phoneSong{}) {
		t.Errorf("a phone naming nothing now was shown as %+v, want its name alone", shown)
	}
}
