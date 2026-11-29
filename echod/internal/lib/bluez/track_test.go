//go:build linux

package bluez

import (
	"strings"
	"testing"
	"time"

	"github.com/godbus/dbus/v5"
)

func trackVariant(title, artist, album string, ms uint32) dbus.Variant {
	return dbus.MakeVariant(map[string]dbus.Variant{
		"Title": dbus.MakeVariant(title), "Artist": dbus.MakeVariant(artist),
		"Album": dbus.MakeVariant(album), "Duration": dbus.MakeVariant(ms),
		"TrackNumber": dbus.MakeVariant(uint32(3)),
	})
}

// A phone's song is read from its addressed player's Track as bluetoothd says it changes: a new song,
// a pause, a seek. Another app's player naming a song is not the music's, and the player going takes
// the song with it.
func TestAPhonesSongIsFollowedFromItsPlayer(t *testing.T) {
	dev := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	p0, p1 := dev+"/avrcp/player0", dev+"/avrcp/player1"
	a := &Adapter{devices: map[dbus.ObjectPath]*Device{}, players: map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}}
	var heard []PlayerTrack
	a.TrackChanged.Listen(func(t PlayerTrack) { heard = append(heard, t) })
	props := func(path dbus.ObjectPath, ifc string, props map[string]dbus.Variant) {
		a.signal(&dbus.Signal{Path: path, Name: propsIfc + ".PropertiesChanged", Body: []any{ifc, props, []string{}}})
	}
	last := func() PlayerTrack {
		t.Helper()
		if len(heard) == 0 {
			t.Fatal("no song heard")
		}
		return heard[len(heard)-1]
	}

	a.signal(&dbus.Signal{Name: objMgrIfc + ".InterfacesAdded", Body: []any{dev, map[string]map[string]dbus.Variant{
		controlIfc: {"Player": dbus.MakeVariant(p1)},
	}}})
	a.signal(&dbus.Signal{Name: objMgrIfc + ".InterfacesAdded", Body: []any{p1, map[string]map[string]dbus.Variant{playerIfc: {
		"Status": dbus.MakeVariant("playing"), "Position": dbus.MakeVariant(uint32(12000)),
		"Track": trackVariant("Africa", "Toto", "Toto IV", 295000),
	}}}})
	want := PlayerTrack{Device: dev, Player: p1, Title: "Africa", Artist: "Toto", Album: "Toto IV",
		Duration: 295 * time.Second, Status: "playing", Position: 12 * time.Second, PositionSaid: true}
	if got := last(); got != want {
		t.Fatalf("heard %+v, want %+v", got, want)
	}

	n := len(heard)
	a.signal(&dbus.Signal{Name: objMgrIfc + ".InterfacesAdded", Body: []any{p0, map[string]map[string]dbus.Variant{playerIfc: {
		"Status": dbus.MakeVariant("paused"), "Track": trackVariant("A podcast", "", "", 0),
	}}}})
	props(p0, playerIfc, map[string]dbus.Variant{"Track": trackVariant("Another podcast", "", "", 0)})
	if len(heard) != n {
		t.Fatalf("another app's player was heard: %+v", heard[n:])
	}

	props(p1, playerIfc, map[string]dbus.Variant{"Status": dbus.MakeVariant("paused")})
	if got := last(); got.Status != "paused" || got.Title != "Africa" || got.PositionSaid {
		t.Errorf("a pause was heard as %+v", got)
	}
	props(p1, playerIfc, map[string]dbus.Variant{"Track": trackVariant("Rosanna", "Toto", "Toto IV", 331000)})
	if got := last(); got.Title != "Rosanna" || got.Duration != 331*time.Second || got.PositionSaid {
		t.Errorf("a new song was heard as %+v", got)
	}
	props(p1, playerIfc, map[string]dbus.Variant{"Position": dbus.MakeVariant(uint32(60000))})
	if got := last(); got.Position != time.Minute || !got.PositionSaid || got.Title != "Rosanna" {
		t.Errorf("a seek was heard as %+v", got)
	}
	n = len(heard)
	props(p1, playerIfc, map[string]dbus.Variant{"Shuffle": dbus.MakeVariant("off")})
	if len(heard) != n {
		t.Errorf("a change that is not the song's was heard: %+v", heard[n:])
	}
	if got := a.Song(dev); got.Title != "Rosanna" || got.PositionSaid {
		t.Errorf("Song is %+v", got)
	}

	// The phone's control moving to the other app: its song is the one now.
	props(dev, controlIfc, map[string]dbus.Variant{"Player": dbus.MakeVariant(p0)})
	if got := last(); got.Player != p0 || got.Title != "Another podcast" {
		t.Errorf("the newly addressed player's song was heard as %+v", got)
	}
	a.signal(&dbus.Signal{Name: objMgrIfc + ".InterfacesRemoved", Body: []any{p0, []string{playerIfc}}})
	a.signal(&dbus.Signal{Name: objMgrIfc + ".InterfacesRemoved", Body: []any{p1, []string{playerIfc}}})
	if got := last(); got != (PlayerTrack{Device: dev}) {
		t.Errorf("with the players gone the song is %+v, want none", got)
	}
	if got := a.Song(dev); got.Title != "" {
		t.Errorf("Song is still %+v", got)
	}
}

// The songs of the phones already connected are read with everything else when the adapter opens.
func TestSongsAreReadAtOpen(t *testing.T) {
	dev := dbus.ObjectPath("/org/bluez/hci0/dev_11_22_33_44_55_66")
	players := map[dbus.ObjectPath]map[string]map[string]dbus.Variant{}
	addPlayers(players, dev+"/avrcp/player0", map[string]map[string]dbus.Variant{playerIfc: {
		"Status": dbus.MakeVariant("playing"), "Position": dbus.MakeVariant(uint32(1500)),
		"Track": trackVariant("Africa", "Toto", "", 0), "Equalizer": dbus.MakeVariant("off"),
	}})
	if _, ok := players[dev+"/avrcp/player0"][playerIfc]["Equalizer"]; ok {
		t.Error("a property the song does not need was kept")
	}
	got := songOf(players, dev)
	if got.Title != "Africa" || got.Artist != "Toto" || got.Position != 1500*time.Millisecond || got.Status != "playing" {
		t.Errorf("read %+v", got)
	}
	if got := songOf(players, "/org/bluez/hci0/dev_00_00_00_00_00_00"); got.Player != "" || got.Title != "" {
		t.Errorf("a device with no player has %+v", got)
	}
}

func TestAPhonesSongTextIsCleaned(t *testing.T) {
	long := strings.Repeat("a", 300)
	cases := map[string]string{
		"Song":                   "Song",
		"  two\nlines\r ":        "twolines",
		"\u202Eevil\u202C":       "evil",
		"tab\there":              "tabhere",
		"Caf\u00e9 \u97f3\u697d": "Caf\u00e9 \u97f3\u697d",
		long:                     long[:songLen],
	}
	for in, want := range cases {
		if got := songText(dbus.MakeVariant(in)); got != want {
			t.Errorf("songText(%q) = %q, want %q", in, got, want)
		}
	}
	if got := songText(dbus.MakeVariant(uint32(3))); got != "" {
		t.Errorf("a non-string title = %q, want empty", got)
	}
}
