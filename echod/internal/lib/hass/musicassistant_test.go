package hass

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fakeStates answers Home Assistant's /api/states with what it has, as it sends it.
func fakeStates(t *testing.T, states []map[string]any) *httptest.Server {
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/states" {
			http.NotFound(w, r)
			return
		}
		if err := json.NewEncoder(w).Encode(states); err != nil {
			t.Error(err)
		}
	}))
}

// Music Assistant's player for this device is found by the name the device announces to it, because what
// it used to be found by is not what Music Assistant puts there any more.
//
// active_queue reads like the entity id of the device's own player and is a queue id: `up<id>` on the
// device this was found on, which is that entity's unique_id as well. Compared with the device's own
// player entity id it matched nothing, so every caller got an empty string — the resume after a pause, the
// favorite for a Music Assistant track, and the leave before a stop in a grouped room. On the device it
// showed up as a station playing with Music Assistant's track still on the screen.
func TestTheMusicAssistantPlayerIsFoundByName(t *testing.T) {
	states := []map[string]any{
		{"entity_id": "media_player.hall_techo5_hall_speaker",
			"attributes": map[string]any{"friendly_name": "Techo5 Hall Speaker"}},
		// A queue named for the device as well, which is not the thing to ask to unjoin.
		{"entity_id": "media_player.hallway_queue",
			"attributes": map[string]any{"friendly_name": "Hallway",
				"app_id": "music_assistant", "mass_player_type": "queue"}},
		{"entity_id": "media_player.hallway",
			"attributes": map[string]any{"friendly_name": "Hallway",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up0000abcd"}},
		{"entity_id": "media_player.porch",
			"attributes": map[string]any{"friendly_name": "Porch",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up1111abcd"}},
		{"entity_id": "media_player.something_else",
			"attributes": map[string]any{"friendly_name": "Something else"}},
	}
	srv := fakeStates(t, states)
	defer srv.Close()
	c := &Client{acc: access{URL: srv.URL, Token: "secret"}, http: &http.Client{}}

	got, err := c.MusicAssistantFor("media_player.hall_techo5_hall_speaker", "Hallway", "")
	if err != nil {
		t.Fatal(err)
	}
	if got != "media_player.hallway" {
		t.Errorf("MusicAssistantFor = %q, want the player named for this device, not its queue", got)
	}

	// Nothing named for the device is no answer, rather than any media player going.
	srv2 := fakeStates(t, []map[string]any{
		{"entity_id": "media_player.porch",
			"attributes": map[string]any{"friendly_name": "Porch",
				"app_id": "music_assistant", "mass_player_type": "player"}},
	})
	defer srv2.Close()
	c2 := &Client{acc: access{URL: srv2.URL, Token: "secret"}, http: &http.Client{}}
	if got, err := c2.MusicAssistantFor("media_player.hall_techo5_hall_speaker", "Hallway", ""); err != nil || got != "" {
		t.Errorf("MusicAssistantFor = %q %v with nothing named for the device, want empty", got, err)
	}

	// And the older shape still answers first: a queue attribute holding this device's own player.
	srv3 := fakeStates(t, []map[string]any{
		{"entity_id": "media_player.legacy",
			"attributes": map[string]any{"friendly_name": "Not the device's name at all",
				"app_id": "music_assistant", "active_queue": "media_player.hall_techo5_hall_speaker"}},
	})
	defer srv3.Close()
	c3 := &Client{acc: access{URL: srv3.URL, Token: "secret"}, http: &http.Client{}}
	if got, err := c3.MusicAssistantFor("media_player.hall_techo5_hall_speaker", "Hallway", ""); err != nil ||
		got != "media_player.legacy" {
		t.Errorf("MusicAssistantFor = %q %v, want the queue match to go on answering", got, err)
	}

	// And a queue named for the device is no answer at all when no player is: it is not the thing to
	// resume or unjoin, so it is not the fallback either.
	srv4 := fakeStates(t, []map[string]any{
		{"entity_id": "media_player.hallway_queue",
			"attributes": map[string]any{"friendly_name": "Hallway",
				"app_id": "music_assistant", "mass_player_type": "queue"}},
	})
	defer srv4.Close()
	c4 := &Client{acc: access{URL: srv4.URL, Token: "secret"}, http: &http.Client{}}
	if got, err := c4.MusicAssistantFor("media_player.hall_techo5_hall_speaker", "Hallway", ""); err != nil ||
		got != "" {
		t.Errorf("MusicAssistantFor = %q %v for a queue alone, want empty", got, err)
	}

	// Home Assistant gave the clean entity id to Music Assistant's player and the device's own ESPHome
	// entity a "_speaker" one, so own is itself the Music Assistant player to resume (#485). It is the
	// last resort, so a differently-named player's queue or a non-own player of the name still comes first.
	srv5 := fakeStates(t, []map[string]any{
		{"entity_id": "media_player.show8",
			"attributes": map[string]any{"friendly_name": "Show8",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up2222abcd"}},
	})
	defer srv5.Close()
	c5 := &Client{acc: access{URL: srv5.URL, Token: "secret"}, http: &http.Client{}}
	if got, err := c5.MusicAssistantFor("media_player.show8", "Show8", ""); err != nil ||
		got != "media_player.show8" {
		t.Errorf("MusicAssistantFor = %q %v when own is the Music Assistant player, want it as the last resort", got, err)
	}

	// A non-own player of the name is still preferred over own.
	srv6 := fakeStates(t, []map[string]any{
		{"entity_id": "media_player.show8",
			"attributes": map[string]any{"friendly_name": "Show8",
				"app_id": "music_assistant", "mass_player_type": "player"}},
		{"entity_id": "media_player.show8_2",
			"attributes": map[string]any{"friendly_name": "Show8",
				"app_id": "music_assistant", "mass_player_type": "player"}},
	})
	defer srv6.Close()
	c6 := &Client{acc: access{URL: srv6.URL, Token: "secret"}, http: &http.Client{}}
	if got, err := c6.MusicAssistantFor("media_player.show8", "Show8", ""); err != nil ||
		got != "media_player.show8_2" {
		t.Errorf("MusicAssistantFor = %q %v, want the non-own player preferred over own", got, err)
	}
}

// Music Assistant 2.10 renames its player after the HA device name once someone names the device in
// Home Assistant (#672). Three cases from the issue: accent added, underscore-to-space, prefix removed.
func TestTheMusicAssistantPlayerIsFoundByHADeviceName(t *testing.T) {
	// Case 1: device's own name has no accent, HA name and MA player name have one.
	// Device.Name = "Esszimmer", HA name = "Ésszimmer", MA player = "Ésszimmer".
	states1 := []map[string]any{
		{"entity_id": "media_player.esszimmer_techo5_esszimmer_speaker",
			"attributes": map[string]any{"friendly_name": "Esszimmer Speaker"}},
		{"entity_id": "media_player.esszimmer_ma",
			"attributes": map[string]any{"friendly_name": "Ésszimmer",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up0001aaaa"}},
	}
	srv1 := fakeStates(t, states1)
	defer srv1.Close()
	c1 := &Client{acc: access{URL: srv1.URL, Token: "secret"}, http: &http.Client{}}
	got1, err1 := c1.MusicAssistantFor("media_player.esszimmer_techo5_esszimmer_speaker", "Esszimmer", "Ésszimmer")
	if err1 != nil {
		t.Fatal(err1)
	}
	if got1 != "media_player.esszimmer_ma" {
		t.Errorf("case 1 (accent): MusicAssistantFor = %q, want media_player.esszimmer_ma", got1)
	}

	// Case 2: device's own name has underscores from first run, HA name uses spaces, MA player follows HA.
	// Device.Name = "Room_Name", HA name = "Room Name", MA player = "Room Name".
	states2 := []map[string]any{
		{"entity_id": "media_player.room_name_techo5_room_name_speaker",
			"attributes": map[string]any{"friendly_name": "Room_Name Speaker"}},
		{"entity_id": "media_player.room_name_ma",
			"attributes": map[string]any{"friendly_name": "Room Name",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up0002bbbb"}},
	}
	srv2 := fakeStates(t, states2)
	defer srv2.Close()
	c2 := &Client{acc: access{URL: srv2.URL, Token: "secret"}, http: &http.Client{}}
	got2, err2 := c2.MusicAssistantFor("media_player.room_name_techo5_room_name_speaker", "Room_Name", "Room Name")
	if err2 != nil {
		t.Fatal(err2)
	}
	if got2 != "media_player.room_name_ma" {
		t.Errorf("case 2 (underscore→space): MusicAssistantFor = %q, want media_player.room_name_ma", got2)
	}

	// Case 3: device's own name includes the model prefix, HA name is just the room, MA player follows HA.
	// Device.Name = "EchoSpot Wohnzimmer", HA name = "Wohnzimmer", MA player = "Wohnzimmer".
	states3 := []map[string]any{
		{"entity_id": "media_player.echospot_wohnzimmer_techo5_speaker",
			"attributes": map[string]any{"friendly_name": "EchoSpot Wohnzimmer Speaker"}},
		{"entity_id": "media_player.wohnzimmer_ma",
			"attributes": map[string]any{"friendly_name": "Wohnzimmer",
				"app_id": "music_assistant", "mass_player_type": "player", "active_queue": "up0003cccc"}},
	}
	srv3 := fakeStates(t, states3)
	defer srv3.Close()
	c3 := &Client{acc: access{URL: srv3.URL, Token: "secret"}, http: &http.Client{}}
	got3, err3 := c3.MusicAssistantFor("media_player.echospot_wohnzimmer_techo5_speaker", "EchoSpot Wohnzimmer", "Wohnzimmer")
	if err3 != nil {
		t.Fatal(err3)
	}
	if got3 != "media_player.wohnzimmer_ma" {
		t.Errorf("case 3 (prefix removed): MusicAssistantFor = %q, want media_player.wohnzimmer_ma", got3)
	}

	// A match by device name (name) is preferred over a match by HA name (haName), because name is what
	// Music Assistant uses when no one has renamed the device in Home Assistant.
	states4 := []map[string]any{
		{"entity_id": "media_player.dot_speaker",
			"attributes": map[string]any{"friendly_name": "Dot Speaker"}},
		{"entity_id": "media_player.dot_ma_by_device_name",
			"attributes": map[string]any{"friendly_name": "Küche",
				"app_id": "music_assistant", "mass_player_type": "player"}},
		{"entity_id": "media_player.dot_ma_by_ha_name",
			"attributes": map[string]any{"friendly_name": "Kitchen",
				"app_id": "music_assistant", "mass_player_type": "player"}},
	}
	srv4 := fakeStates(t, states4)
	defer srv4.Close()
	c4 := &Client{acc: access{URL: srv4.URL, Token: "secret"}, http: &http.Client{}}
	got4, err4 := c4.MusicAssistantFor("media_player.dot_speaker", "Küche", "Kitchen")
	if err4 != nil {
		t.Fatal(err4)
	}
	if got4 != "media_player.dot_ma_by_device_name" {
		t.Errorf("name preferred over haName: MusicAssistantFor = %q, want media_player.dot_ma_by_device_name", got4)
	}
}
