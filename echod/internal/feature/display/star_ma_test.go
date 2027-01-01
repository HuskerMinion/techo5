//go:build !dot

package display

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// starServer is a Music Assistant that plays queueItem on queue q1 and holds libItem in its library; it
// records the commands it is sent.
type starServer struct {
	mu                 sync.Mutex
	queueItem, libItem string
	queueName          string // the queue's own name for its item, "Song" when empty
	commands           []string
	args               []map[string]any
	refuseAdd          bool
}

func (s *starServer) calls() ([]string, []map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.commands...), append([]map[string]any(nil), s.args...)
}

// useStarServer points the star at s, on a device whose player plays from queue q1, and puts it all back
// after the test.
func useStarServer(t *testing.T, s *starServer) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var c struct {
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
		}
		_ = json.Unmarshal(body, &c)
		s.mu.Lock()
		s.commands, s.args = append(s.commands, c.Command), append(s.args, c.Args)
		q, lib, refuseAdd, name := s.queueItem, s.libItem, s.refuseAdd, s.queueName
		s.mu.Unlock()
		if name == "" {
			name = "Song"
		}
		switch c.Command {
		case "player_queues/get":
			io.WriteString(w, `{"queue_id":"q1","active":true,"state":"playing","current_item":{"name":"`+name+`","media_item":`+q+`}}`)
		case "music/item_by_uri":
			io.WriteString(w, lib)
		case "music/favorites/add_item":
			if refuseAdd {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			io.WriteString(w, `null`)
		default:
			io.WriteString(w, `null`)
		}
	}))
	t.Cleanup(srv.Close)
	oldClient, oldQueue, oldRetry, oldSave := maStarClient, maStarQueue, maStarRetry, maStarSaveNow
	maStarClient = func() (musicassistant.Client, bool) { return musicassistant.Client{URL: srv.URL, Token: "t"}, true }
	maStarQueue = func() string { return "q1" }
	maStarRetry = 10 * time.Millisecond
	resetMAStar()
	t.Cleanup(func() {
		maStarClient, maStarQueue, maStarRetry, maStarSaveNow = oldClient, oldQueue, oldRetry, oldSave
		resetMAStar()
	})
}

func resetMAStar() {
	maStar.mu.Lock()
	maStar.key, maStar.known, maStar.fav, maStar.uri, maStar.kind = "", false, false, "", ""
	maStar.mu.Unlock()
}

// waitStar asks for the star of rd until Music Assistant's word on it is in, or a second has gone.
func waitStar(t *testing.T, d *Display, rd home.Radio, key string) (known, fav bool) {
	t.Helper()
	for end := time.Now().Add(time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if known, fav = d.maStarNow(rd, key); known {
			return
		}
	}
	return
}

const plexSong = `{"item_id":"7","provider":"plex--a1","name":"Song","media_type":"track","uri":"plex--a1://track/7","favorite":false}`

// A press does by the star what Music Assistant says: an empty star adds, a filled one removes, and
// without its word the press saves as it always has.
func TestStarChoice(t *testing.T) {
	for _, c := range []struct {
		known, fav bool
		want       starPress
	}{{false, false, starSave}, {false, true, starSave}, {true, false, starAdd}, {true, true, starRemove}} {
		if got := starChoice(c.known, c.fav); got != c.want {
			t.Errorf("known %v fav %v: %v, want %v", c.known, c.fav, got, c.want)
		}
	}
}

// Without Music Assistant on the device the star has no word from it, so it shows and saves as it did.
func TestStarWithoutMusicAssistant(t *testing.T) {
	old := maStarClient
	t.Cleanup(func() { maStarClient = old; resetMAStar() })
	maStarClient = func() (musicassistant.Client, bool) { return musicassistant.Client{}, false }
	resetMAStar()
	d := &Display{poke: make(chan struct{}, 1)}
	rd := home.Radio{Title: "Song", Now: "Radio"}
	if known, _ := d.maStarNow(rd, "Song\x00Radio"); known {
		t.Error("a word from a Music Assistant the device does not have")
	}
	if handled, _, err := maStarPress("Song\x00Radio"); handled || err != nil {
		t.Errorf("press handled %v, %v: want the old save", handled, err)
	}
}

// A service's track (Plex here) the queue does not mark is a favorite when the library's item is: the
// library is asked, once for the track, and the star fills. A press then removes it by its library id.
func TestStarShowsAndRemovesTheLibraryFavorite(t *testing.T) {
	s := &starServer{queueItem: plexSong,
		libItem: `{"item_id":"52","provider":"library","name":"Song","media_type":"track","uri":"library://track/52","favorite":true}`}
	useStarServer(t, s)
	d := &Display{poke: make(chan struct{}, 1)}
	rd := home.Radio{Title: "Song", Now: "Music Assistant"}
	key := "Song\x00Music Assistant"
	known, fav := waitStar(t, d, rd, key)
	if !known || !fav {
		t.Fatalf("star known %v fav %v, want a filled star", known, fav)
	}
	// More frames ask nothing more.
	for range 5 {
		d.maStarNow(rd, key)
	}
	if cmds, _ := s.calls(); len(cmds) != 2 || cmds[0] != "player_queues/get" || cmds[1] != "music/item_by_uri" {
		t.Errorf("asked %v, want the queue and the library item once", cmds)
	}
	handled, on, err := maStarPress(key)
	if !handled || on || err != nil {
		t.Fatalf("press: handled %v on %v err %v", handled, on, err)
	}
	cmds, args := s.calls()
	last := len(cmds) - 1
	if cmds[last] != "music/favorites/remove_item" || args[last]["library_item_id"] != "52" || args[last]["media_type"] != "track" {
		t.Errorf("removed with %q %v", cmds[last], args[last])
	}
	if known, fav := d.maStarNow(rd, key); !known || fav {
		t.Errorf("after the press: known %v fav %v, want an empty star", known, fav)
	}
}

// An empty star adds the queue's item by its address, and fills; when Music Assistant refuses the add,
// the old save (Home Assistant's favorite button) is tried instead.
func TestStarAddsTheFavorite(t *testing.T) {
	s := &starServer{queueItem: plexSong, libItem: plexSong}
	useStarServer(t, s)
	d := &Display{poke: make(chan struct{}, 1)}
	rd := home.Radio{Title: "Song", Now: "Music Assistant"}
	key := "Song\x00Music Assistant"
	if known, fav := waitStar(t, d, rd, key); !known || fav {
		t.Fatalf("star known %v fav %v, want an empty star", known, fav)
	}
	handled, on, err := maStarPress(key)
	if !handled || !on || err != nil {
		t.Fatalf("press: handled %v on %v err %v", handled, on, err)
	}
	cmds, args := s.calls()
	last := len(cmds) - 1
	if cmds[last] != "music/favorites/add_item" || args[last]["item"] != "plex--a1://track/7" {
		t.Errorf("added with %q %v", cmds[last], args[last])
	}
	if known, fav := d.maStarNow(rd, key); !known || !fav {
		t.Errorf("after the press: known %v fav %v, want a filled star", known, fav)
	}

	// Taken out and added again, this time refused by Music Assistant.
	resetMAStar()
	if known, _ := waitStar(t, d, rd, key); !known {
		t.Fatal("no word after the reset")
	}
	s.mu.Lock()
	s.refuseAdd = true
	s.mu.Unlock()
	saved := false
	maStarSaveNow = func() error { saved = true; return nil }
	if handled, on, err := maStarPress(key); !handled || !on || err != nil || !saved {
		t.Errorf("refused add: handled %v on %v err %v, saved the old way %v", handled, on, err, saved)
	}
}

// A queue playing something other than what the page names, and a player followed from another room,
// have no word on the star: it stays as it always was.
func TestStarNoWordForAnotherTrack(t *testing.T) {
	s := &starServer{queueItem: `{"item_id":"8","provider":"library","name":"Another","media_type":"track","uri":"library://track/8","favorite":true}`,
		libItem:   `{"item_id":"8","provider":"library","name":"Another","media_type":"track","uri":"library://track/8","favorite":true}`,
		queueName: "Another"}
	useStarServer(t, s)
	d := &Display{poke: make(chan struct{}, 1)}
	rd := home.Radio{Title: "Morning Hour", Now: "Station"}
	if known, _ := waitStar(t, d, rd, "Morning Hour\x00Station"); known {
		t.Error("a word on a track the queue does not play")
	}
	if known, _ := d.maStarNow(home.Radio{Title: "Song", Followed: true}, "Song\x00"); known {
		t.Error("a word on another room's player")
	}
	// The same track, known here and now playing in another room: the press is not answered from here.
	maStar.mu.Lock()
	maStar.key, maStar.known, maStar.fav = "Song\x00", true, true
	maStar.mu.Unlock()
	d.maStarNow(home.Radio{Title: "Song", Followed: true}, "Song\x00")
	if handled, _, _ := maStarPress("Song\x00"); handled {
		t.Error("a press on another room's track was answered with this room's word")
	}
}
