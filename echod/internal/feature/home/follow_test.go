package home

import (
	"fmt"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// setFollowed points the follow at players with no connection behind them, as heard() leaves them.
func setFollowed(t *testing.T, entities ...string) {
	t.Helper()
	followed.mu.Lock()
	followed.players = nil
	for _, e := range entities {
		followed.players = append(followed.players, &player{entity: e})
	}
	followed.mu.Unlock()
	t.Cleanup(func() {
		followed.mu.Lock()
		for _, p := range followed.players {
			if p.pauseEnd != nil {
				p.pauseEnd.Stop()
			}
		}
		followed.players = nil
		followed.mu.Unlock()
	})
}

// The followed player is on the page while it plays a named track and this device plays nothing; its
// state reaches the page as it is; Done puts it away until the next track; and a player that is merely
// on, or one that stopped, is nothing to show.
func TestTheFollowedPlayerIsOnThePageUntilItIsPutAway(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	f := Get()

	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "on", Attrs: map[string]any{"friendly_name": "Kitchen"}})
	if Following() {
		t.Fatal("a player that is on with nothing playing is on the page")
	}

	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{
		"friendly_name": "Kitchen", "media_title": "Song One", "media_artist": "A Band", "media_album_name": "An Album",
	}})
	if !Following() {
		t.Fatal("a playing track is not on the page")
	}
	r := withFollowed(Radio{Chosen: "a station", Received: true}) // another player's song replaces a received one
	if !r.Followed || !r.Playing || r.Paused || r.Now != "Kitchen" || r.Title != "Song One" || r.Artist != "A Band" ||
		r.Album != "An Album" || r.Chosen != "" || !r.Music || r.Received {
		t.Errorf("page = %+v", r)
	}

	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "paused", Attrs: map[string]any{"media_title": "Song One", "media_artist": "A Band"}})
	if r := withFollowed(Radio{}); !r.Paused || r.Playing || r.Now != kitchen {
		t.Errorf("paused page = %+v (an unnamed player is named by its entity)", r)
	}

	f.DismissFollowed()
	if Following() {
		t.Error("Done did not put the track away")
	}
	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{"media_title": "Song Two", "media_artist": "A Band"}})
	if !Following() {
		t.Error("the next track did not bring the page back")
	}

	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "idle", Attrs: map[string]any{"media_title": "Song Two"}})
	if Following() {
		t.Error("an idle player is still on the page")
	}

	// A state for a player no longer followed is a late one from the last follow, and is dropped.
	f.heard("media_player.den", hass.LiveEntity{ID: "media_player.den", State: "playing", Attrs: map[string]any{"media_title": "Elsewhere"}})
	if Following() {
		t.Error("a player not followed got onto the page")
	}
}

// The select offers none, the chosen players and Home Assistant's list, each once; an option that is not
// a media player follows nothing.
func TestFollowOptions(t *testing.T) {
	got := followOptions(config.Home{FollowPlayer: "media_player.den", FollowMore: []string{"media_player.patio"},
		PlayerSources: []string{"media_player.kitchen", "media_player.den"}})
	want := []string{followNone, "media_player.den", "media_player.patio", "media_player.kitchen"}
	if len(got) != len(want) {
		t.Fatalf("options = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("options = %v, want %v", got, want)
		}
	}
	for v, want := range map[string]string{followNone: "", "light.lamp": "", " media_player.den ": "media_player.den",
		"media_player.x') }}{{ y": ""} {
		if got := followEntity(v); got != want {
			t.Errorf("followEntity(%q) = %q, want %q", v, got, want)
		}
	}
}

// A pause keeps the page only for a while: a Sonos that is stopped stays paused on its last track for
// good. A player first heard paused, as after a restart, is not put on the page until it plays, and a
// reconnect that hears the same pause again does not start it over.
func TestAPausedFollowedPlayerLetsThePageGo(t *testing.T) {
	const den = "media_player.den"
	setFollowed(t, den)
	f := Get()
	track := map[string]any{"media_title": "Song One", "media_artist": "A Band"}

	f.heard(den, hass.LiveEntity{ID: den, State: "paused", Attrs: track})
	if Following() {
		t.Fatal("a player only ever heard paused is on the page")
	}

	f.heard(den, hass.LiveEntity{ID: den, State: "playing", Attrs: track})
	f.heard(den, hass.LiveEntity{ID: den, State: "paused", Attrs: track})
	if !Following() {
		t.Fatal("a fresh pause took the page away")
	}

	// The pause began a while ago; hearing it again (a reconnect) keeps that time.
	followed.mu.Lock()
	followedPlayer(den).pausedAt = time.Now().Add(-followPausedFor - time.Second)
	followed.mu.Unlock()
	f.heard(den, hass.LiveEntity{ID: den, State: "unavailable"})
	f.heard(den, hass.LiveEntity{ID: den, State: "paused", Attrs: track})
	if Following() {
		t.Error("a long pause is still on the page")
	}

	f.heard(den, hass.LiveEntity{ID: den, State: "playing", Attrs: track})
	if !Following() {
		t.Error("playing again did not bring the page back")
	}
}

// Music Assistant pauses a Sonos by stopping it where it is: idle with the track still named (#345).
// An idle straight from playing is a pause, kept for followPausedFor and shown paused so the page's play
// resumes it; it stays one as the player's details change. An idle after a real pause is the queue
// emptied, and so is one with no track named, and another player's idle is not a pause at all.
func TestAMusicAssistantIdleAfterPlayingIsAPause(t *testing.T) {
	const office, den = "media_player.office", "media_player.den"
	setFollowed(t, office, den)
	f := Get()
	ma := map[string]any{"media_title": "Song One", "media_artist": "A Band", "app_id": "music_assistant"}
	paused := func() bool {
		followed.mu.Lock()
		defer followed.mu.Unlock()
		p := shownLocked()
		return p != nil && p.state == "paused"
	}

	f.heard(office, hass.LiveEntity{ID: office, State: "playing", Attrs: ma})
	f.heard(office, hass.LiveEntity{ID: office, State: "idle", Attrs: ma})
	if !Following() || !paused() {
		t.Fatal("a Music Assistant idle straight from playing is not shown paused")
	}
	f.heard(office, hass.LiveEntity{ID: office, State: "idle", Attrs: map[string]any{
		"media_title": "Song One", "media_artist": "A Band", "app_id": "music_assistant", "volume_level": 0.3}})
	if !Following() || !paused() {
		t.Error("a second idle (a volume change) ended the pause")
	}
	followed.mu.Lock()
	followedPlayer(office).pausedAt = time.Now().Add(-followPausedFor - time.Second)
	followed.mu.Unlock()
	if Following() {
		t.Error("an idle pause outlasts followPausedFor")
	}

	f.heard(office, hass.LiveEntity{ID: office, State: "playing", Attrs: ma})
	f.heard(office, hass.LiveEntity{ID: office, State: "paused", Attrs: ma})
	f.heard(office, hass.LiveEntity{ID: office, State: "idle", Attrs: ma})
	if Following() {
		t.Error("an idle after a real pause (the queue emptied) is still on the page")
	}

	f.heard(office, hass.LiveEntity{ID: office, State: "playing", Attrs: ma})
	f.heard(office, hass.LiveEntity{ID: office, State: "idle", Attrs: map[string]any{"app_id": "music_assistant"}})
	if Following() {
		t.Error("an idle with no track named is on the page")
	}

	// The last song of the queue played out: idle at its end is the music over, not a pause.
	f.heard(office, hass.LiveEntity{ID: office, State: "playing", Attrs: ma})
	f.heard(office, hass.LiveEntity{ID: office, State: "idle", Attrs: map[string]any{
		"media_title": "Song One", "media_artist": "A Band", "app_id": "music_assistant",
		"media_position": 213.0, "media_duration": 214.0}})
	if Following() {
		t.Error("an idle at the end of the song (the queue finished) is taken as a pause")
	}

	track := map[string]any{"media_title": "Song Two", "media_artist": "A Band"}
	f.heard(den, hass.LiveEntity{ID: den, State: "playing", Attrs: track})
	f.heard(den, hass.LiveEntity{ID: den, State: "idle", Attrs: track})
	if Following() {
		t.Error("an idle from a player that is not Music Assistant's is taken as a pause")
	}
}

// With several players followed, the page shows the one that started playing last; when it stops, one
// still playing takes the page; Done on one hands the page to another; and the buttons and the lyrics'
// place go with whichever is on the page.
func TestSeveralFollowedPlayersTakeThePageInTurn(t *testing.T) {
	const kitchen, den = "media_player.kitchen", "media_player.den"
	setFollowed(t, kitchen, den)
	f := Get()
	play := func(e, title string, at float64) {
		f.heard(e, hass.LiveEntity{ID: e, State: "playing", Attrs: map[string]any{
			"friendly_name": e, "media_title": title, "media_artist": "A Band", "media_position": at}})
	}
	now := func() string { return withFollowed(Radio{}).Now }

	play(kitchen, "Song One", 1)
	if !Following() || now() != kitchen {
		t.Fatalf("one player playing: page shows %q", now())
	}
	time.Sleep(2 * time.Millisecond) // the den starts after the kitchen
	play(den, "Song Two", 2)
	if now() != den {
		t.Fatalf("the player that started last is not on the page: %q", now())
	}
	if p, ok := followedPos(); !ok || p.Title != "Song Two" {
		t.Errorf("lyrics place = %+v, %v; want the den's", p, ok)
	}
	if shownFollowed() != den {
		t.Errorf("buttons and favorite go to %q, want the den", shownFollowed())
	}

	play(kitchen, "Song Three", 3) // a new track on a player already playing is not a new start
	if now() != den {
		t.Errorf("a track change on the kitchen took the page from the den: %q", now())
	}

	f.heard(den, hass.LiveEntity{ID: den, State: "idle"})
	if now() != kitchen {
		t.Fatalf("the den stopped and the kitchen, still playing, did not take the page: %q", now())
	}

	play(den, "Song Two", 2)
	f.heard(den, hass.LiveEntity{ID: den, State: "paused", Attrs: map[string]any{"media_title": "Song Two", "media_artist": "A Band"}})
	if now() != kitchen {
		t.Errorf("a paused player is shown over one playing: %q", now())
	}

	f.DismissFollowed() // Done on the kitchen's track
	if now() != den {
		t.Errorf("Done on the kitchen did not hand the page to the paused den: %q", now())
	}
	f.DismissFollowed()
	if Following() {
		t.Error("Done on both still shows one")
	}
}

// Followed reads a config from before there could be several the same, and FollowPlayers keeps the first
// where a select and an older release look for it.
func TestFollowedPlayersAreKept(t *testing.T) {
	if got := (config.Home{FollowPlayer: "media_player.den"}).Followed(); len(got) != 1 || got[0] != "media_player.den" {
		t.Errorf("one from before = %v", got)
	}
	if got := (config.Home{FollowMore: []string{"media_player.x"}}).Followed(); got != nil {
		t.Errorf("more with no first = %v, want none", got)
	}
	h := config.Home{FollowPlayer: "media_player.a", FollowMore: []string{"media_player.b", "media_player.a", "", "media_player.c"}}
	if got := h.Followed(); len(got) != 3 || got[0] != "media_player.a" || got[1] != "media_player.b" || got[2] != "media_player.c" {
		t.Errorf("followed = %v", got)
	}
	if followOption(h) != "media_player.a" || followOption(config.Home{}) != followNone {
		t.Error("the select does not show the first chosen, or None")
	}
}

// Ticking another player keeps what was heard of those already followed: the song put away with Done
// stays away, and the page does not move.
func TestTickingAnotherKeepsTheFollowedState(t *testing.T) {
	const kitchen, den = "media_player.kitchen", "media_player.den"
	config.Use(filepath.Join(t.TempDir(), "config.json"))
	setFollowed(t, kitchen)
	f := Get()
	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{"media_title": "Song One", "media_artist": "A Band"}})
	f.DismissFollowed()
	if err := config.Set().Home().FollowPlayers([]string{kitchen, den}); err != nil {
		t.Fatal(err)
	}
	f.restartFollow()
	t.Cleanup(func() {
		followed.mu.Lock()
		if followed.cancel != nil {
			followed.cancel()
			followed.cancel = nil
		}
		followed.mu.Unlock()
	})
	if Following() {
		t.Error("ticking the den brought back the kitchen's song put away with Done")
	}
	followed.mu.Lock()
	n := len(followed.players)
	followed.mu.Unlock()
	if n != 2 {
		t.Errorf("following %d players, want 2", n)
	}
}

// volumeCalls stands in for Home Assistant's actions, keeping each volume_set sent.
func volumeCalls(t *testing.T) <-chan map[string]any {
	t.Helper()
	sent := make(chan map[string]any, 10)
	was := followCall
	followCall = func(domain, service string, data map[string]any) error {
		if domain == "media_player" && service == "volume_set" {
			sent <- data
		}
		return nil
	}
	t.Cleanup(func() {
		// What is still going out goes to this test's stand-in, not the next test's.
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			followVolumeSend.Lock()
			busy := followVolumeSend.sending
			followVolumeSend.Unlock()
			if !busy {
				break
			}
		}
		followCall = was
	})
	return sent
}

// A swipe's step of the volume on a followed player's page is that player's: a volume_set for its
// entity, a step of this device's own range from the level it said, kept between 0 and 1 (#825).
func TestAVolumeStepReachesTheFollowedPlayer(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	sent := volumeCalls(t)
	f := Get()
	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{
		"media_title": "Song One", "volume_level": 0.4, "supported_features": float64(4 | 8 | 1024),
	}})

	level, ok := f.FollowVolumeStep(+3)
	if !ok || level != 0.5 {
		t.Fatalf("FollowVolumeStep(+3) = %v, %v; want 0.5, true", level, ok)
	}
	select {
	case d := <-sent:
		if d["entity_id"] != kitchen || d["volume_level"] != 0.5 {
			t.Errorf("volume_set %v, want the kitchen at 0.5", d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no volume_set sent")
	}

	// The next step goes on from the level just set, not from the one Home Assistant said before it.
	if level, _ := f.FollowVolumeStep(-1); level != 0.47 {
		t.Errorf("a step down from 0.5 = %v, want 0.47", level)
	}
	<-sent
	followed.mu.Lock()
	followed.players[0].volume = 0.99
	followed.mu.Unlock()
	if level, _ := f.FollowVolumeStep(+2); level != 1 {
		t.Errorf("a step past the top = %v, want 1", level)
	}
	<-sent
}

// The level shown follows the followed player's volume_level as Home Assistant says it changed, there
// or in the speaker's own app; the first level heard is no change, and a level set from here is not put
// back by a state sent before it (#825).
func TestTheFollowedPlayersVolumeIsFollowed(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	volumeCalls(t)
	f := Get()
	var heard []float64
	t.Cleanup(f.FollowVolume.Listen(func(v float64) { heard = append(heard, v) }))
	state := func(vol float64) {
		f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{
			"media_title": "Song One", "volume_level": vol, "supported_features": float64(4),
		}})
	}

	state(0.3)
	if len(heard) != 0 {
		t.Fatalf("the first level heard was shown: %v", heard)
	}
	state(0.3)
	state(0.6)
	if len(heard) != 1 || heard[0] != 0.6 {
		t.Fatalf("levels shown %v, want [0.6]", heard)
	}
	if level, _ := f.FollowVolumeStep(+3); level != 0.7 {
		t.Fatalf("a step up from 0.6 = %v, want 0.7", level)
	}
	state(0.6) // sent before the set reached the player
	if level, _ := f.FollowVolumeStep(0); level != 0.7 {
		t.Errorf("the level is %v after an older state, want 0.7 still", level)
	}
	was := followVolumeHold
	followVolumeHold = 0
	t.Cleanup(func() { followVolumeHold = was })
	followed.mu.Lock()
	followed.players[0].volumeHeld = time.Time{}
	followed.mu.Unlock()
	state(0.25)
	if heard[len(heard)-1] != 0.25 {
		t.Errorf("levels shown %v, want the last 0.25", heard)
	}
}

// A followed player that does not take a volume, or says none, leaves the step to this device's own
// speaker, as does a page with no followed player on it (#825).
func TestAVolumeStepWithoutAFollowedVolumeIsThisDevices(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	sent := volumeCalls(t)
	f := Get()
	var heard []float64
	t.Cleanup(f.FollowVolume.Listen(func(v float64) { heard = append(heard, v) }))

	if _, ok := f.FollowVolumeStep(+1); ok {
		t.Error("a step with nothing followed on the page went to the player")
	}
	for _, attrs := range []map[string]any{
		{"media_title": "Song One", "volume_level": 0.4},                                          // no features
		{"media_title": "Song One", "volume_level": 0.5, "supported_features": float64(1 | 1024)}, // pause, volume step
		{"media_title": "Song One", "supported_features": float64(4)},                             // no level
	} {
		f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: attrs})
		if _, ok := f.FollowVolumeStep(+1); ok {
			t.Errorf("a step went to a player with %v", attrs)
		}
	}
	if len(heard) != 0 {
		t.Errorf("levels shown %v for a player that takes none", heard)
	}
	select {
	case d := <-sent:
		t.Errorf("volume_set %v sent", d)
	case <-time.After(50 * time.Millisecond):
	}
}

// A slider moving under a finger sends the followed player's level a few times a second at the most:
// one at once, then only the newest of those that came meanwhile, and the last one always (#825).
func TestAFollowedSliderDoesNotFloodHomeAssistant(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	was := followVolumeEvery
	followVolumeEvery = 200 * time.Millisecond
	t.Cleanup(func() { followVolumeEvery = was }) // after volumeCalls' cleanup has waited for the sends
	sent := volumeCalls(t)
	f := Get()
	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{
		"media_title": "Song One", "volume_level": 0.2, "supported_features": float64(4),
	}})

	if !f.SetFollowVolume(0.3) {
		t.Fatal("SetFollowVolume refused")
	}
	first := <-sent
	start := time.Now()
	for _, v := range []float64{0.35, 0.4, 0.45, 0.5} {
		f.SetFollowVolume(v)
	}
	last := <-sent
	if first["volume_level"] != 0.3 || last["volume_level"] != 0.5 {
		t.Errorf("sent %v then %v, want 0.3 then the last, 0.5", first["volume_level"], last["volume_level"])
	}
	if took := time.Since(start); took < 150*time.Millisecond {
		t.Errorf("the second level went %v after the first, want it held back", took)
	}
	select {
	case d := <-sent:
		t.Errorf("a level in between was sent too: %v", d)
	case <-time.After(300 * time.Millisecond):
	}
	if v, ok := f.FollowVolumeNow(); !ok || v.Level != 0.5 {
		t.Errorf("FollowVolumeNow = %+v, %v; want the level set, 0.5", v, ok)
	}
}

// A level moved up on a muted followed player that takes volume_mute unmutes it first, as a volume
// press unmutes this device's own speaker; a level moved down leaves it muted (#825).
func TestMovingAFollowedVolumeUpUnmutesIt(t *testing.T) {
	const kitchen = "media_player.kitchen"
	setFollowed(t, kitchen)
	var mu sync.Mutex
	var calls []string
	was := followCall
	followCall = func(domain, service string, data map[string]any) error {
		mu.Lock()
		calls = append(calls, fmt.Sprint(service, " ", data["is_volume_muted"], data["volume_level"]))
		mu.Unlock()
		return nil
	}
	t.Cleanup(func() { followCall = was })
	waitSent := func() {
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			followVolumeSend.Lock()
			busy := followVolumeSend.sending
			followVolumeSend.Unlock()
			if !busy {
				return
			}
		}
	}
	f := Get()
	f.heard(kitchen, hass.LiveEntity{ID: kitchen, State: "playing", Attrs: map[string]any{
		"media_title": "Song One", "volume_level": 0.4, "is_volume_muted": true, "supported_features": float64(4 | 8),
	}})
	if v, _ := f.FollowVolumeNow(); !v.Muted || v.Name != kitchen {
		t.Errorf("FollowVolumeNow = %+v, want muted and named by its entity", v)
	}
	f.SetFollowVolume(0.3)
	waitSent()
	f.SetFollowVolume(0.5)
	waitSent()
	mu.Lock()
	got := fmt.Sprint(calls)
	mu.Unlock()
	if want := "[volume_set <nil> 0.3 volume_mute false <nil> volume_set <nil> 0.5]"; got != want {
		t.Errorf("calls %s, want %s", got, want)
	}
	if v, _ := f.FollowVolumeNow(); v.Muted {
		t.Error("still muted after the level went up")
	}
}
