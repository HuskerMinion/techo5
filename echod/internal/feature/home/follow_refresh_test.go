package home

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// fakePlayers is a Home Assistant whose media players are what the returned function was last given.
func fakePlayers(t *testing.T) (set func(ids ...string)) {
	t.Helper()
	var body atomic.Value
	set = func(ids ...string) {
		list := []map[string]any{}
		for _, id := range ids {
			list = append(list, map[string]any{"entity_id": id, "state": "idle", "attributes": map[string]any{}})
		}
		b, err := json.Marshal(list)
		if err != nil {
			t.Fatal(err)
		}
		body.Store(b)
	}
	set()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/states" {
			_, _ = w.Write(body.Load().([]byte))
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	config.Use(filepath.Join(dir, "state.json"))
	was := hass.Path
	hass.Path = filepath.Join(dir, "hass.json")
	t.Cleanup(func() { hass.Path = was })
	if err := hass.Get().Set(srv.URL, "token"); err != nil {
		t.Fatal(err)
	}
	return set
}

// Home Assistant is asked to connect again for the first list of players after a start, and not when one
// comes or goes later: each time, every entity of the device is unavailable for a moment. The screen's
// list has the new player all the same, and choosing it there has Home Assistant read the options again.
func TestAPlayerThatComesLaterDoesNotReconnect(t *testing.T) {
	if !hasScreen {
		t.Skip("no screen to follow a player on")
	}
	set := fakePlayers(t)
	f := newFeature(t)
	f.buildFollowSelect()
	var asked atomic.Int32
	t.Cleanup(component.Reconnect.Listen(func(struct{}) { asked.Add(1) }))
	anHourLater := func() {
		f.mu.Lock()
		f.playersAt = time.Now().Add(-sourcesEvery - time.Second)
		f.mu.Unlock()
	}

	set("media_player.kitchen")
	f.refreshPlayers()
	if n := asked.Load(); n != 1 {
		t.Fatalf("the first list asked for %d reconnects, want 1", n)
	}
	f.followRead() // Home Assistant connected again

	anHourLater()
	set("media_player.kitchen", "media_player.tv_2")
	f.refreshPlayers()
	if n := asked.Load(); n != 1 {
		t.Errorf("a player that came later asked for %d more reconnects", n-1)
	}
	if got := f.followOpts.Get(); !slices.Contains(got, "media_player.tv_2") {
		t.Errorf("the new player is not offered: %v", got)
	}

	t.Cleanup(func() { f.setFollowed(nil) })
	f.ChooseFollow("media_player.kitchen")
	if n := asked.Load(); n != 1 {
		t.Errorf("choosing a player Home Assistant knows asked for %d more reconnects", n-1)
	}
	f.ChooseFollow("media_player.tv_2")
	if n := asked.Load(); n != 2 {
		t.Errorf("choosing a player Home Assistant was not told of asked for %d reconnects, want 1", n-1)
	}
	f.followRead()

	anHourLater()
	set("media_player.kitchen")
	f.refreshPlayers()
	if n := asked.Load(); n != 2 {
		t.Errorf("a player that went asked for %d more reconnects", n-2)
	}
}
