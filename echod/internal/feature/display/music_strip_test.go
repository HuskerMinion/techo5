//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/touch"
)

// The strip takes over from the full page once the setting's time has gone by for a track, straight
// away for a page somebody swiped away, never when the setting keeps the full page, and not while a
// tap on the strip's song has brought the page back.
func TestWhenTheMusicGoesInTheStrip(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	d := &Display{}
	now := time.Unix(1_790_000_000, 0)
	song := home.Radio{Title: "Africa", Now: "Music Assistant"}

	if d.stripDue(now, song, true) {
		t.Fatal("the strip showed with the setting on Full page")
	}
	if d.stripDue(now, song, false) {
		t.Fatal("a page put away became a strip with the setting on Full page")
	}

	if err := config.Set().Screen().MusicStrip(10); err != nil {
		t.Fatal(err)
	}
	if d.stripDue(now, song, true) {
		t.Error("the strip showed before the ten seconds were up")
	}
	if !d.stripDue(now.Add(11*time.Second), song, true) {
		t.Error("the strip did not show after ten seconds")
	}
	if !d.stripDue(now, song, false) {
		t.Error("a page put away did not go in the strip")
	}

	// The next track starts its own ten seconds.
	next := home.Radio{Title: "Rosanna", Now: "Music Assistant"}
	if d.stripDue(now.Add(12*time.Second), next, true) {
		t.Error("a new track went straight into the strip")
	}

	// A tap on the strip's song brings the page back for a while.
	d.stripFullUntil = now.Add(40 * time.Second)
	if d.stripDue(now.Add(30*time.Second), next, true) {
		t.Error("the strip came back while the tap's page should be up")
	}
	if !d.stripDue(now.Add(41*time.Second), next, true) {
		t.Error("the strip did not come back after the tap's page ran out")
	}
}

// Strip at once skips the full now-playing page on every start, track change, and metadata update,
// while still letting a tap on the strip's song open the full page and letting quiet paused tracks
// clear after stripQuietAway.
func TestStripAtOnceShowsNoFullPage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	idx := slices.Index(stripOptions, "Strip at once")
	if idx < 0 {
		t.Fatal("Strip at once option missing from stripOptions")
	}
	setStrip(nil, idx)
	if got := config.Get().Screen.MusicStrip; got != stripAtOnce {
		t.Fatalf("saved MusicStrip = %d, want %d", got, stripAtOnce)
	}

	d := &Display{}
	now := time.Unix(1_790_000_000, 0)
	song := home.Radio{Title: "Africa", Now: "Music Assistant"}

	if !d.stripDue(now, song, true) {
		t.Error("Strip at once showed the full page when a track started")
	}
	if !d.stripDue(now.Add(500*time.Millisecond), song, true) {
		t.Error("Strip at once showed the full page half a second into the track")
	}

	next := home.Radio{Title: "Rosanna", Now: "Music Assistant"}
	if !d.stripDue(now.Add(5*time.Second), next, true) {
		t.Error("Strip at once showed the full page on a track change")
	}

	updated := home.Radio{Title: "Rosanna", Now: "Music Assistant · Radio"}
	if !d.stripDue(now.Add(6*time.Second), updated, true) {
		t.Error("Strip at once showed the full page when track metadata changed")
	}

	// Tapping the strip's song still opens the full page until stripFullUntil expires.
	d.stripFullUntil = now.Add(40 * time.Second)
	if d.stripDue(now.Add(30*time.Second), updated, true) {
		t.Error("the strip covered the full page opened by tapping the song")
	}
	if !d.stripDue(now.Add(40*time.Second), updated, true) {
		t.Error("Strip at once did not return to the strip when the tap's full page expired")
	}

	// A paused track that went quiet still clears out of the strip after stripQuietAway.
	d.awayQuiet = true
	d.musicQuiet.since = now.Add(50 * time.Second)
	if !d.stripDue(now.Add(50*time.Second+stripQuietAway-time.Second), updated, false) {
		t.Error("a paused track left the strip before stripQuietAway")
	}
	if d.stripDue(now.Add(50*time.Second+stripQuietAway), updated, false) {
		t.Error("a paused track stayed in the strip after stripQuietAway")
	}
}

// With an idle streamed dashboard up, Strip at once keeps the dashboard shown when a track starts or
// changes instead of flashing the full now-playing page over it, while the other Now playing choices
// still bring up the full page first.
func TestStripAtOnceKeepsIdleDashboardUp(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardStreamed); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Idle(true); err != nil {
		t.Fatal(err)
	}
	f := dashboard.Get()
	t.Cleanup(func() {
		f.ClearOverride()
		f.Close()
		_ = config.Set().Dashboard().Mode(config.DashboardOff)
		_ = config.Set().Dashboard().Idle(false)
	})

	step := func(d *Display, now time.Time, rd home.Radio, sunrise bool) scene {
		s := scene{phase: "idle", radio: rd, nowPlaying: true}
		d.applyStripLocked(&s, now, sunrise)
		d.dashScene(&s, false)
		return s
	}

	now := time.Unix(1_790_000_000, 0)
	song := home.Radio{Title: "Africa", Now: "Music Assistant"}
	next := home.Radio{Title: "Rosanna", Now: "Music Assistant"}

	setStrip(nil, slices.Index(stripOptions, "Strip at once"))
	d := &Display{}
	s := step(d, now, song, false)
	if s.nowPlaying {
		t.Error("Strip at once left nowPlaying set when a track started")
	}
	if !s.strip {
		t.Error("Strip at once did not set strip when a track started")
	}
	if !s.showDash || s.dashMode != config.DashboardStreamed {
		t.Errorf("idle streamed dashboard hidden on track start: showDash=%v mode=%q", s.showDash, s.dashMode)
	}

	s = step(d, now.Add(5*time.Second), next, false)
	if s.nowPlaying || !s.strip || !s.showDash {
		t.Errorf("idle streamed dashboard disturbed on track change: nowPlaying=%v strip=%v showDash=%v",
			s.nowPlaying, s.strip, s.showDash)
	}

	// Under the sunrise light no strip is drawn, and Strip at once still clears the full page.
	s = step(d, now.Add(10*time.Second), home.Radio{Title: "Hold the Line", Now: "Music Assistant"}, true)
	if s.nowPlaying || s.strip {
		t.Errorf("Strip at once under sunrise light: nowPlaying=%v strip=%v, want both false", s.nowPlaying, s.strip)
	}

	// The other choices still show the full page first, taking over from an idle dashboard.
	for _, label := range []string{"Full page", "Strip after 10 s", "Strip after 30 s"} {
		setStrip(nil, slices.Index(stripOptions, label))
		other := &Display{}
		s := step(other, now, song, false)
		if !s.nowPlaying || s.strip || s.showDash {
			t.Errorf("%s on track start: nowPlaying=%v strip=%v showDash=%v, want true/false/false",
				label, s.nowPlaying, s.strip, s.showDash)
		}
	}

	// Without a dashboard, Strip at once shows only the strip over the clock.
	if err := config.Set().Dashboard().Mode(config.DashboardOff); err != nil {
		t.Fatal(err)
	}
	setStrip(nil, slices.Index(stripOptions, "Strip at once"))
	clock := &Display{}
	s = step(clock, now, song, false)
	if s.nowPlaying || !s.strip || s.showDash {
		t.Errorf("Strip at once on clock: nowPlaying=%v strip=%v showDash=%v, want false/true/false",
			s.nowPlaying, s.strip, s.showDash)
	}
}

// Explicitly opening Now Playing (the library's Now Playing button or the Music Assistant tile via
// showMusicPage) always shows the full page for stripFull, under both Strip at once and the timed
// strip choices once a track is past its seconds, rather than closing the idle dashboard onto
// clock+strip.
func TestShowMusicPageShowsFullPage(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Dashboard().Mode(config.DashboardStreamed); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Dashboard().Idle(true); err != nil {
		t.Fatal(err)
	}
	f := dashboard.Get()
	t.Cleanup(func() {
		f.ClearOverride()
		f.Close()
		_ = config.Set().Dashboard().Mode(config.DashboardOff)
		_ = config.Set().Dashboard().Idle(false)
	})

	song := home.Radio{Title: "Africa", Now: "Music Assistant"}
	for _, label := range []string{"Strip at once", "Strip after 10 s", "Strip after 30 s"} {
		setStrip(nil, slices.Index(stripOptions, label))
		now := time.Now()
		d := &Display{poke: make(chan struct{}, 1), dash: true, dashLibrary: &librarySheet{}}

		// Prime the track as having played long enough to already be in the strip.
		d.mu.Lock()
		_ = d.stripDue(now.Add(-time.Minute), song, true)
		before := d.stripDue(now, song, true)
		d.mu.Unlock()
		if !before {
			t.Fatalf("%s: expected track to be in the strip before showMusicPage", label)
		}

		d.showMusicPage()

		d.mu.Lock()
		dashUp, libUp := d.dash, d.dashLibrary != nil
		d.mu.Unlock()
		if dashUp || libUp {
			t.Errorf("%s: showMusicPage left dash=%v library=%v", label, dashUp, libUp)
		}

		after := time.Now()
		s := scene{phase: "idle", radio: song, nowPlaying: true}
		d.mu.Lock()
		d.applyStripLocked(&s, after, false)
		d.mu.Unlock()
		d.dashScene(&s, false)
		if !s.nowPlaying || s.strip || s.showDash {
			t.Errorf("%s: showMusicPage landed on nowPlaying=%v strip=%v showDash=%v, want true/false/false",
				label, s.nowPlaying, s.strip, s.showDash)
		}

		d.mu.Lock()
		expired := d.stripDue(after.Add(stripFull+time.Second), song, true)
		d.mu.Unlock()
		if !expired {
			t.Errorf("%s: strip did not return after stripFull expired", label)
		}
	}
}

// Putting the full Now Playing page away (SwipeRight, Done / endMusic, or quietAway) after a tap on
// the strip's song clears stripFullUntil, so a track change within stripFull does not flash the full
// page under Strip at once.
func TestPuttingAwayMusicPageClearsStripFullUntil(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	setStrip(nil, slices.Index(stripOptions, "Strip at once"))

	newDisplay := func() *Display {
		return &Display{
			r:            newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh))),
			poke:         make(chan struct{}, 1),
			on:           true,
			view:         voice.State{Phase: "idle"},
			showingStrip: true,
		}
	}

	tapStripSong := func(t *testing.T, d *Display) time.Time {
		t.Helper()
		before := time.Now()
		sr := d.r.stripSong(false)
		d.gesture(touch.Gesture{Kind: touch.Tap, X: (sr.Min.X + sr.Max.X) / 2, Y: (sr.Min.Y + sr.Max.Y) / 2})
		d.mu.Lock()
		until := d.stripFullUntil
		d.showingStrip, d.showingPlaying = false, true
		d.mu.Unlock()
		if !until.After(before) {
			t.Fatal("tapping the strip song did not set stripFullUntil")
		}
		return before
	}

	checkNextTrack := func(t *testing.T, name string, d *Display, since time.Time) {
		t.Helper()
		d.mu.Lock()
		away, until := d.away, d.stripFullUntil
		d.mu.Unlock()
		if !away {
			t.Fatalf("%s did not put the page away", name)
		}
		if !until.IsZero() {
			t.Errorf("%s left stripFullUntil set (%v)", name, until)
		}
		next := home.Radio{Title: "Rosanna", Now: "Music Assistant"}
		s := scene{phase: "idle", radio: next, nowPlaying: !d.putAway(next, true, true)}
		d.mu.Lock()
		d.applyStripLocked(&s, since.Add(5*time.Second), false)
		d.mu.Unlock()
		if s.nowPlaying || !s.strip {
			t.Errorf("%s: track change within stripFull showed nowPlaying=%v strip=%v, want false/true",
				name, s.nowPlaying, s.strip)
		}
	}

	d := newDisplay()
	tappedAt := tapStripSong(t, d)
	d.gesture(touch.Gesture{Kind: touch.SwipeRight, X: showWide / 2, Y: showHigh / 2})
	checkNextTrack(t, "SwipeRight", d, tappedAt)

	d = newDisplay()
	tappedAt = tapStripSong(t, d)
	d.endMusic()
	checkNextTrack(t, "Done", d, tappedAt)

	d = newDisplay()
	tappedAt = tapStripSong(t, d)
	d.mu.Lock()
	d.musicQuiet.since = tappedAt.Add(-pausedAway)
	d.mu.Unlock()
	d.quietAway(tappedAt.Add(time.Second), home.Radio{Title: "Africa", Now: "Music Assistant"}, true, true, false)
	checkNextTrack(t, "quietAway", d, tappedAt)
}
