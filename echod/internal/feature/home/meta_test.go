package home

import (
	"context"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ygelfand/go-esphome-device/api"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/hastate"
	"github.com/HuskerMinion/techo5/echod/internal/lib/radiometa"
)

// setMetaMedia swaps the player hooks playingStation and Radio read, restoring them when the test
// finishes so no package global leaks into another test.
func setMetaMedia(t *testing.T, playing func() (bool, bool), live func() bool) {
	t.Helper()
	oldPlaying, oldLive := mediaPlaying, mediaLive
	mediaPlaying, mediaLive = playing, live
	t.Cleanup(func() { mediaPlaying, mediaLive = oldPlaying, oldLive })
}

// sendHAState puts state on entity in hastate as Home Assistant would.
func sendHAState(t *testing.T, entity, state string) {
	t.Helper()
	if err := hastate.Get().Handle(context.Background(), nil,
		&api.HomeAssistantStateResponse{EntityId: entity, State: state}); err != nil {
		t.Fatal(err)
	}
}

// waitMetaPoke waits for the metadata poller to be woken once.
func waitMetaPoke(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(2 * time.Second):
		t.Fatal("the radio metadata poller was not poked")
	}
}

// A non-radio URL playing (a plain media URL from play_media, an unclaimed Home Assistant proxy URL,
// or a local sound file) with a stale value still sitting in Home Assistant's Radio.Now entity must
// follow nothing and clear any station the poller and radio sensors held before it.
func TestNonRadioURLWithStaleNowEntityFollowsNothing(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	const nowEntity = "input_text.meta_test_stale_now"
	if err := config.Set().Home().Radio(config.Radio{Now: nowEntity}); err != nil {
		t.Fatal(err)
	}
	sendHAState(t, nowEntity, "WAY LOUD")

	var live atomic.Bool
	setMetaMedia(t, func() (bool, bool) { return true, false }, live.Load)

	f := &Feature{metaPoke: make(chan struct{}, 2)}
	f.buildRadioSensors()
	f.meta = meta{station: "WAY LOUD", now: radiometa.Now{Title: "Old Song", Artist: "Old Band"}}
	f.showRadio(f.meta)

	// Plain WAV URL from play_media: not live radio, so playingStation returns "" and refreshMeta
	// clears the stale station and sensors.
	const wavURL = "http://198.51.100.1/test.wav"
	live.Store(f.liveURL(wavURL))
	if live.Load() {
		t.Fatal("a plain WAV URL was marked live")
	}
	f.played(wavURL)
	waitMetaPoke(t, f.metaPoke)

	if got := f.playingStation(); got != "" {
		t.Fatalf("playingStation() = %q while a non-radio WAV plays, want empty", got)
	}
	if r := f.Radio(); r.Now != "" || r.Title != "" || r.Artist != "" {
		t.Errorf("Radio() while a non-radio WAV plays = {Now:%q Title:%q Artist:%q}, want empty",
			r.Now, r.Title, r.Artist)
	}

	f.refreshMeta(context.Background())
	if f.meta.station != "" {
		t.Errorf("meta.station = %q after refreshMeta, want cleared", f.meta.station)
	}
	if got := f.radioStationTxt.Get(); got != "" {
		t.Errorf("radio_station sensor = %q, want empty", got)
	}
	if got := f.radioArtistTxt.Get(); got != "" {
		t.Errorf("radio_artist sensor = %q, want empty", got)
	}
	if got := f.radioTitleTxt.Get(); got != "" {
		t.Errorf("radio_title sensor = %q, want empty", got)
	}

	// An unclaimed ffmpeg_proxy URL (for example a transcoded clip or TTS file) is not radio either.
	const proxyWAV = "http://198.51.100.1/api/esphome/ffmpeg_proxy/abc/test.wav"
	live.Store(f.liveURL(proxyWAV))
	if live.Load() {
		t.Fatal("an unclaimed proxy URL was marked live")
	}
	f.played(proxyWAV)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "" {
		t.Errorf("playingStation() = %q for an unclaimed proxy URL, want empty", got)
	}
	if got := f.Radio().Now; got != "" {
		t.Errorf("Radio().Now = %q for an unclaimed proxy URL, want empty", got)
	}

	// A local sound file Home Assistant serves (/local/sleep/rain_deep.mp3) keeps its file name on
	// the Now Playing page, but is not a radio station for the metadata poller to follow.
	const rainURL = "http://198.51.100.1/local/sleep/rain_deep.mp3"
	live.Store(f.liveURL(rainURL))
	if live.Load() {
		t.Fatal("a local sound file was marked live")
	}
	f.played(rainURL)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "" {
		t.Errorf("playingStation() = %q for a local sound file, want empty", got)
	}
	if got := f.Radio().Now; got != "Rain deep" {
		t.Errorf("Radio().Now = %q for a local sound file, want %q", got, "Rain deep")
	}
}

// A station started by the radio (one of the device's own stations, or one from a Radio Browser
// list) is marked live when its stream starts and keeps being followed; once a non-radio URL
// replaces it, following stops.
func TestStationStartedByRadioStillFollows(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	const nowEntity = "input_text.meta_test_started_now"
	if err := config.Set().Home().Radio(config.Radio{Now: nowEntity}); err != nil {
		t.Fatal(err)
	}
	sendHAState(t, nowEntity, "WAY LOUD")

	var live atomic.Bool
	setMetaMedia(t, func() (bool, bool) { return true, false }, live.Load)

	f := &Feature{metaPoke: make(chan struct{}, 2)}

	// Own / direct station started by the radio.
	const ownURL = "http://198.51.100.2/own.mp3"
	f.mu.Lock()
	f.askStation("KXYZ")
	f.playingOwn("KXYZ", ownURL)
	f.mu.Unlock()
	live.Store(f.liveURL(ownURL))
	if !live.Load() {
		t.Fatal("the device's own station was not marked live")
	}
	if got := f.playingStation(); got != "KXYZ" {
		t.Fatalf("playingStation() = %q for an own station, want %q", got, "KXYZ")
	}

	// Radio Browser station played through Home Assistant's proxy.
	const rbURL = "http://198.51.100.2/api/esphome/ffmpeg_proxy/rb/1.wav"
	f.mu.Lock()
	f.askStation("Sample Jazz")
	f.chosen, f.listed, f.listedAt = "Sample Jazz", "Sample Jazz", time.Now()
	f.mu.Unlock()
	live.Store(f.liveURL(rbURL))
	if !live.Load() {
		t.Fatal("a Radio Browser station was not marked live")
	}
	f.played(rbURL)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "Sample Jazz" {
		t.Fatalf("playingStation() = %q for a Radio Browser station, want %q", got, "Sample Jazz")
	}

	// A non-radio clip arriving afterwards without a Stop drops live and stops following.
	const clipURL = "http://198.51.100.2/clip.wav"
	live.Store(f.liveURL(clipURL))
	if live.Load() {
		t.Fatal("a clip after a station was marked live")
	}
	f.played(clipURL)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "" {
		t.Errorf("playingStation() = %q once a non-radio clip replaced the station, want empty", got)
	}
}

// A radio station played through Home Assistant's proxy (where the station name is not in the URL)
// still follows via Home Assistant's Radio.Now entity: whether tapped on the device, started from
// Home Assistant before its stream arrived, or adopted by stationStarted just after its stream
// arrived.
func TestProxyStationStillFollowsViaNowEntity(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	const (
		nowEntity = "input_text.meta_test_proxy_now"
		script    = "script.meta_test_play_station"
	)
	if err := config.Set().Home().Radio(config.Radio{Now: nowEntity, Service: script}); err != nil {
		t.Fatal(err)
	}
	sendHAState(t, nowEntity, "WAY LOUD")

	var live atomic.Bool
	var curURL atomic.Value
	setMetaMedia(t, func() (bool, bool) { return true, false }, live.Load)
	oldMark := markLive
	markLive = func(u string) bool {
		if cur, _ := curURL.Load().(string); cur == u {
			live.Store(true)
			return true
		}
		return false
	}
	t.Cleanup(func() { markLive = oldMark })

	// Favorite tapped on the device, delivered through Home Assistant's proxy.
	f := &Feature{metaPoke: make(chan struct{}, 2)}
	f.mu.Lock()
	f.askStation("WAY LOUD")
	f.chosen = "WAY LOUD"
	f.mu.Unlock()
	const proxy1 = "http://198.51.100.3/api/esphome/ffmpeg_proxy/x/1.wav"
	curURL.Store(proxy1)
	live.Store(f.liveURL(proxy1))
	if !live.Load() {
		t.Fatal("a favorite played through the proxy was not marked live")
	}
	f.played(proxy1)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "WAY LOUD" {
		t.Fatalf("playingStation() = %q for a tapped proxy favorite, want %q", got, "WAY LOUD")
	}
	if got := f.Radio().Now; got != "WAY LOUD" {
		t.Errorf("Radio().Now = %q for a tapped proxy favorite, want %q", got, "WAY LOUD")
	}

	// Station started from Home Assistant after the earlier station has been playing past the
	// initial liveClaim window (within liveClaim, stationStarted intentionally ignores trailing
	// Radio.Now updates from the stream that just started), with Radio.Now updating just before
	// the new proxy stream arrives.
	f.mu.Lock()
	f.claimedAt = time.Now().Add(-liveClaim - time.Second)
	f.urlAt = f.claimedAt
	f.mu.Unlock()
	sendHAState(t, nowEntity, "KXYZ")
	f.stationStarted(hastate.Update{Key: hastate.Key{Entity: nowEntity}, Value: "KXYZ"})
	const proxy2 = "http://198.51.100.3/api/esphome/ffmpeg_proxy/x/2.wav"
	curURL.Store(proxy2)
	live.Store(f.liveURL(proxy2))
	if !live.Load() {
		t.Fatal("a proxy stream after Radio.Now changed was not marked live")
	}
	f.played(proxy2)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "KXYZ" {
		t.Fatalf("playingStation() = %q for a Home Assistant started proxy station, want %q", got, "KXYZ")
	}
	if got := f.Radio().Now; got != "KXYZ" {
		t.Errorf("Radio().Now = %q for a Home Assistant started proxy station, want %q", got, "KXYZ")
	}

	// Station started from Home Assistant where the proxy stream arrives just before the radio
	// script turns on (for example the same station started again, so Radio.Now does not change):
	// stationStarted adopts it, marks it live, and wakes the poller.
	f2 := &Feature{metaPoke: make(chan struct{}, 2)}
	const proxy3 = "http://198.51.100.3/api/esphome/ffmpeg_proxy/x/3.wav"
	curURL.Store(proxy3)
	live.Store(f2.liveURL(proxy3))
	if live.Load() {
		t.Fatal("a proxy stream was live before stationStarted arrived")
	}
	f2.played(proxy3)
	waitMetaPoke(t, f2.metaPoke)
	if got := f2.playingStation(); got != "" {
		t.Fatalf("playingStation() = %q before stationStarted adopted the proxy stream, want empty", got)
	}

	f2.stationStarted(hastate.Update{Key: hastate.Key{Entity: script}, Value: "on"})
	waitMetaPoke(t, f2.metaPoke)
	if !live.Load() {
		t.Fatal("stationStarted did not mark the adopted proxy stream live")
	}
	if got := f2.playingStation(); got != "KXYZ" {
		t.Fatalf("playingStation() = %q after stationStarted adopted the proxy stream, want %q", got, "KXYZ")
	}
	if got := f2.Radio().Now; got != "KXYZ" {
		t.Errorf("Radio().Now = %q after stationStarted adopted the proxy stream, want %q", got, "KXYZ")
	}

	// Station started from Home Assistant while an earlier proxy station is already playing past
	// liveClaim, where the new proxy stream arrives just before Radio.Now updates: stationStarted
	// adopts the replacement proxy stream, marks it live, and wakes the poller.
	f.mu.Lock()
	f.claimedAt = time.Now().Add(-liveClaim - time.Second)
	f.urlAt = f.claimedAt
	f.mu.Unlock()
	const proxy4 = "http://198.51.100.3/api/esphome/ffmpeg_proxy/x/4.wav"
	curURL.Store(proxy4)
	live.Store(f.liveURL(proxy4))
	if live.Load() {
		t.Fatal("a replacement proxy stream was live before stationStarted arrived")
	}
	f.played(proxy4)
	waitMetaPoke(t, f.metaPoke)
	if got := f.playingStation(); got != "" {
		t.Fatalf("playingStation() = %q before stationStarted adopted the replacement proxy stream, want empty", got)
	}

	sendHAState(t, nowEntity, "WNEW")
	f.stationStarted(hastate.Update{Key: hastate.Key{Entity: nowEntity}, Value: "WNEW"})
	waitMetaPoke(t, f.metaPoke)
	if !live.Load() {
		t.Fatal("stationStarted did not mark the adopted replacement proxy stream live")
	}
	if got := f.playingStation(); got != "WNEW" {
		t.Fatalf("playingStation() = %q after stationStarted adopted the replacement proxy stream, want %q", got, "WNEW")
	}
	if got := f.Radio().Now; got != "WNEW" {
		t.Errorf("Radio().Now = %q after stationStarted adopted the replacement proxy stream, want %q", got, "WNEW")
	}
}

// When nameStream matches a stream URL in Home Assistant's radio station lists and markLive
// succeeds, it wakes the radio metadata poller so title and artist are filled right away.
func TestNameStreamWakesMetaPollerWhenMarkedLive(t *testing.T) {
	oldLookup, oldMark := findListedStation, markLive
	t.Cleanup(func() { findListedStation, markLive = oldLookup, oldMark })

	const streamURL = "http://198.51.100.9/radio.mp3"
	findListedStation = func(u string) string {
		if u == streamURL {
			return "KXYZ"
		}
		return ""
	}
	markOK := true
	markLive = func(u string) bool { return u == streamURL && markOK }

	f := &Feature{metaPoke: make(chan struct{}, 2)}
	f.url = streamURL
	f.nameStream(streamURL)
	waitMetaPoke(t, f.metaPoke)

	// When markLive reports false (e.g. the stream already stopped), the poller is not poked.
	markOK = false
	f.nameStream(streamURL)
	select {
	case <-f.metaPoke:
		t.Error("nameStream poked the metadata poller even though markLive returned false")
	default:
	}
}
