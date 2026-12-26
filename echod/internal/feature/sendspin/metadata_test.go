package sendspin

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Sendspin/sendspin-go/pkg/protocol"
	ssync "github.com/Sendspin/sendspin-go/pkg/sync"
	"github.com/gorilla/websocket"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/media"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
)

// metadataMessage decodes what the server sends, because the tristate encoding only survives the
// round trip through UnmarshalJSON that records which keys were present.
func metadataMessage(t *testing.T, raw string) *protocol.MetadataState {
	t.Helper()
	var m protocol.MetadataState
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatalf("decoding %s: %v", raw, err)
	}
	return &m
}

// A message that only changes part of the track has to leave the rest of it alone. Overwriting the
// whole thing would clear the title every time something else about the track arrived.
func TestAMessageThatChangesPartKeepsTheRest(t *testing.T) {
	var m metadata

	if !m.merge(metadataMessage(t, `{"title":"On Late Nights","artist":"Snorre Kirk","album":"On Late Nights"}`)) {
		t.Fatal("the first track did not count as a change")
	}
	if m.title != "On Late Nights" || m.artist != "Snorre Kirk" || m.album != "On Late Nights" {
		t.Fatalf("merged to %+v", m)
	}

	if m.merge(metadataMessage(t, `{"repeat":"all"}`)) {
		t.Error("a change to something other than the track counted as a change to it")
	}
	if m.title != "On Late Nights" || m.artist != "Snorre Kirk" {
		t.Errorf("the track was cleared by a message that did not mention it: %+v", m)
	}
}

// An explicit null is a clear, and has to be told apart from a key that was not sent: both decode to
// a nil pointer, which is why the merge asks HasField rather than looking at the value.
func TestANullClearsAndAnOmissionDoesNot(t *testing.T) {
	var m metadata
	m.merge(metadataMessage(t, `{"title":"A","artist":"B"}`))

	if !m.merge(metadataMessage(t, `{"artist":null}`)) {
		t.Error("clearing the artist did not count as a change")
	}
	if m.artist != "" {
		t.Errorf("artist = %q after a null, want it cleared", m.artist)
	}
	if m.title != "A" {
		t.Errorf("title = %q, want it left alone by a message that did not mention it", m.title)
	}

	// And a message that carries neither field changes nothing.
	if m.merge(metadataMessage(t, `{}`)) {
		t.Error("an empty message counted as a change")
	}
	if m.title != "A" {
		t.Errorf("title = %q after an empty message", m.title)
	}
}

// Workaround for Music Assistant: switching to a new title with neither artist nor album keys
// clears stale artist and album (aiosendspin omits None fields instead of sending nulls). When a
// message carries either artist or album alongside a new title, the omitted field is preserved for
// servers that send partial deltas (for example the next track by the same artist on a new album).
func TestNewTitleClearsOmittedArtistAndAlbum(t *testing.T) {
	var m metadata
	m.merge(metadataMessage(t, `{"title":"Song A","artist":"Singer A","album":"CAPITAL 958"}`))

	// Same artist, new track and album (artist key omitted as unchanged): artist is preserved.
	if !m.merge(metadataMessage(t, `{"title":"Track 2","album":"Album 2"}`)) {
		t.Fatal("next track by same artist did not count as a change")
	}
	if m.title != "Track 2" || m.artist != "Singer A" || m.album != "Album 2" {
		t.Fatalf("after same-artist track = %+v, want title=Track 2 artist=Singer A album=Album 2", m)
	}

	// Switch to a radio station that sends only title (neither artist nor album keys present).
	if !m.merge(metadataMessage(t, `{"title":"CRI 环球资讯广播"}`)) {
		t.Fatal("switching to station with title only did not count as a change")
	}
	if m.title != "CRI 环球资讯广播" || m.artist != "" || m.album != "" {
		t.Fatalf("after station switch = %+v, want title=CRI 环球资讯广播 artist=\"\" album=\"\"", m)
	}

	// Repeating the same title without artist/album does not clear them.
	m.merge(metadataMessage(t, `{"title":"Song C","artist":"Singer C","album":"Album C"}`))
	if m.merge(metadataMessage(t, `{"title":"Song C"}`)) {
		t.Error("repeating the same title counted as a change")
	}
	if m.artist != "Singer C" || m.album != "Album C" {
		t.Errorf("repeating the same title cleared fields: %+v", m)
	}
}

// A station's tagged title shows as its song; any other title as it came.
func TestCleanTitle(t *testing.T) {
	iheart := `text="Static" song_spot="M" MediaBaseId="3097657" itunesTrackId="0" amgTrackId="-1" amgArtistId="0" TAID="0" TPID="312041972" cartcutId="0442511001" amgArtworkURL="https:///v3/catalog/track/312041972?ops=fit(200,200),format(%22jpeg%22)" length="00:03:25" unsID="-1" spotInstanceId="-1"`
	for in, want := range map[string]string{
		iheart: "Static",
		`Sleep Theory - text="Static" song_spot="M" MediaBaseId="3097657"`: "Static",
		`adContext="aHR0cHM6Ly9uM2NiLWUy"`:                                 "",
		`text="" song_spot="T"`:                                            "",
		"I'll Follow You":                                                  "I'll Follow You",
		`She said text="hi" to me`:                                         `She said text="hi" to me`,
		`Song "Quoted" Title`:                                              `Song "Quoted" Title`,
	} {
		if got := cleanTitle(in); got != want {
			t.Errorf("%q came out %q, want %q", in, got, want)
		}
	}
}

// Music Assistant names the next track up to 20 seconds before it starts, with the time it does: the
// one playing stays on the page, with its position, until then. What the server says before that takes
// the next one's place.
func TestTheNextTrackWaitsForItsTime(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	greeted := make(chan *websocket.Conn, 1)
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		if _, _, err := c.ReadMessage(); err != nil { // client/hello
			return
		}
		hello := `{"type":"server/hello","payload":{"server_id":"test","name":"Test",` +
			`"version":1,"active_roles":["player@v1","metadata@v1"]}}`
		if c.WriteMessage(websocket.TextMessage, []byte(hello)) != nil {
			return
		}
		greeted <- c
		for err == nil {
			_, _, err = c.ReadMessage()
		}
	}))
	defer srv.Close()
	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	s := newSession(conn, newOut(speaker.New()), nil, "Test", func(string) {})
	s.encrypted = true
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = s.run(ctx) }()
	defer func() { cancel(); <-done }()

	server := <-greeted
	// The clock is never answered, so the server's time is this one's.
	names := func(title string, in time.Duration) {
		t.Helper()
		if err := server.WriteMessage(websocket.TextMessage, fmt.Appendf(nil,
			`{"type":"server/state","payload":{"metadata":{"timestamp":%d,"title":%q,"artist":"A Band",`+
				`"progress":{"track_progress":1000,"track_duration":200000,"playback_speed":1000}}}}`,
			time.Now().Add(in).UnixMicro(), title)); err != nil {
			t.Fatal(err)
		}
	}
	shows := func(title string) bool {
		now, _, _ := media.Get().Track()
		_, placed := media.TrackPosition(title)
		return now == title && placed
	}
	becomes := func(title string) {
		t.Helper()
		for end := time.Now().Add(5 * time.Second); !shows(title); time.Sleep(5 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("%q never came up", title)
			}
		}
	}
	names("First", 0)
	becomes("First")
	names("Skipped", 20*time.Second)
	for range 40 {
		time.Sleep(5 * time.Millisecond)
		if !shows("First") {
			now, _, _ := media.Get().Track()
			t.Fatalf("%q is shown, or has no position, while First plays", now)
		}
	}
	names("Second", 100*time.Millisecond)
	becomes("Second")
}

// The current track said again takes back the next one. A server from before 1.0 sends what is new when
// it is, so nothing it sends waits.
func TestTheNextTrackIsTakenBack(t *testing.T) {
	at := func(title string, in time.Duration) protocol.ServerStateMessage {
		return protocol.ServerStateMessage{Metadata: metadataMessage(t,
			fmt.Sprintf(`{"timestamp":%d,"title":%q}`, time.Now().Add(in).UnixMicro(), title))}
	}
	s := &session{clock: ssync.NewClockSync(), encrypted: true}
	s.noticed(at("First", 0))
	s.noticed(at("Second", 10*time.Second))
	if s.due == nil || s.meta.title != "First" {
		t.Fatalf("10 s before the next track: waiting %v, showing %q", s.due != nil, s.meta.title)
	}
	s.noticed(at("First", 0))
	if s.due != nil || s.next != nil || s.meta.title != "First" {
		t.Errorf("taken back: waiting %v, showing %q", s.due != nil, s.meta.title)
	}

	old := &session{clock: ssync.NewClockSync()}
	old.noticed(at("Second", 10*time.Second))
	if old.due != nil || old.meta.title != "Second" {
		t.Errorf("unencrypted: waiting %v, showing %q", old.due != nil, old.meta.title)
	}
}
