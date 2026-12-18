//go:build !dot && !spot

package display

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/voice"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// libraryShow runs library_show with tab, as Home Assistant would.
func libraryShow(t *testing.T, d *Display, tab string) error {
	t.Helper()
	c, err := esphome.NewCall(map[string]any{"tab": tab})
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range d.Actions() {
		if a.Name == "library_show" {
			if len(a.Args) != 1 || a.Args[0].Name != "tab" || a.Args[0].Type != esphome.ArgString {
				t.Fatalf("library_show takes %v", a.Args)
			}
			_, err := a.Run(c)
			libraryShowSettled(t, d)
			return err
		}
	}
	t.Fatal("no library_show action")
	return nil
}

// libraryShowSettled waits, when the library came up, for its own goroutines to be done with the hooks:
// finding this device's player, then loading the tab it opened on. A test changes the hooks (noLibrary)
// for its next case or puts them back at its end, and must not do that under them.
func libraryShowSettled(t *testing.T, d *Display) {
	t.Helper()
	if d.libraryViewNow() == nil {
		return
	}
	waitUntil(t, "the library's player found and its tab loaded", func() bool {
		v := d.libraryViewNow()
		if v == nil {
			return true
		}
		p := v.sheet.current()
		return !v.sheet.finding && !p.loading && (p.loaded || p.problem != "")
	})
}

// libraryShowRig is a display with a drawn dashboard and a Music Assistant that answers every
// question with nothing.
func libraryShowRig(t *testing.T, mode config.DashboardMode) *Display {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "config.json"))
	if err := config.Set().Dashboard().Mode(mode); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = config.Set().Dashboard().Mode(config.DashboardOff) })
	noLibrary(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte(`null`)) }))
	t.Cleanup(srv.Close)
	libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{URL: srv.URL, Token: "tok"}, true }
	return &Display{poke: make(chan struct{}, 1)}
}

// library_show puts the dashboard up with the library over it, on the tab named, singular or plural,
// in any case; empty is the first tab. It plays on this device's player, as a card naming none does.
func TestLibraryShowOpensOnTheTabNamed(t *testing.T) {
	for _, c := range []struct {
		tab  string
		want int
	}{
		{"", libArtists}, {"playlists", libPlaylists}, {" Albums ", libAlbums}, {"track", libTracks},
		{"radio", libRadio}, {"podcasts", libPodcasts}, {"audiobook", libAudiobooks},
		{"favorites", libFavorites}, {"recent", libRecent}, {"queue", libQueue}, {"browse", libBrowse},
	} {
		for _, mode := range []config.DashboardMode{config.DashboardDrawn, config.DashboardTessera} {
			d := libraryShowRig(t, mode)
			if err := libraryShow(t, d, c.tab); err != nil {
				t.Fatalf("%s, %q: %v", mode, c.tab, err)
			}
			d.mu.Lock()
			dash, lib := d.dash, d.dashLibrary
			d.mu.Unlock()
			if !dash || lib == nil {
				t.Fatalf("%s, %q: dashboard up %v, library %v", mode, c.tab, dash, lib != nil)
			}
			if lib.tab != c.want || lib.target != "" || lib.from != "" {
				t.Errorf("%s, %q: on tab %d (want %d), target %q, from %q", mode, c.tab, lib.tab, c.want, lib.target, lib.from)
			}
		}
	}
}

// It takes the place of the forecast and the calendar, as dashboard_show does: they come before the
// dashboard, and would keep the library under them.
func TestLibraryShowOverTheForecastAndTheCalendar(t *testing.T) {
	d := libraryShowRig(t, config.DashboardDrawn)
	d.mu.Lock()
	d.weatherUntil, d.calUntil = time.Now().Add(time.Minute), time.Now().Add(time.Minute)
	d.mu.Unlock()
	if err := libraryShow(t, d, "playlists"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.weatherUntil.IsZero() || !d.calUntil.IsZero() || d.dashLibrary == nil {
		t.Errorf("forecast until %v, calendar until %v, library %v", d.weatherUntil, d.calUntil, d.dashLibrary != nil)
	}
}

// Refused, with the screen as it was and Home Assistant told why: a tab it doesn't know (the search
// among them, with nobody at the keyboard), no Music Assistant, no dashboard the library is drawn over.
func TestLibraryShowRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		tab   string
		mode  config.DashboardMode
		unset bool
	}{
		{"unknown tab", "songs", config.DashboardDrawn, false},
		{"search", "search", config.DashboardDrawn, false},
		{"no Music Assistant", "playlists", config.DashboardDrawn, true},
		{"dashboard off", "playlists", config.DashboardOff, false},
		{"streamed dashboard", "playlists", config.DashboardStreamed, false},
	} {
		d := libraryShowRig(t, c.mode)
		if c.unset {
			libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{}, false }
		}
		if err := libraryShow(t, d, c.tab); err == nil {
			t.Errorf("%s: library_show worked", c.name)
		}
		d.mu.Lock()
		dash, lib := d.dash, d.dashLibrary
		d.mu.Unlock()
		if dash || lib != nil {
			t.Errorf("%s: the screen changed: dashboard %v, library %v", c.name, dash, lib != nil)
		}
	}
}

// At night, on a screen the night put out, the library is lit for and shown over the night clock, used
// as a dashboard a tap on the night light opened is; the night keeps it lit while it is up, and has the
// screen back once it goes.
func TestLibraryShowAtNight(t *testing.T) {
	d := libraryShowRig(t, config.DashboardDrawn)
	d.nightHours = nightHoursSelect(d)
	d.nightStart, d.nightEnd = nightEndSelect(d, true), nightEndSelect(d, false)
	d.view = voice.State{Phase: "idle"}
	d.light = &esphome.Light{
		Base:                esphome.Base{ObjectID: "screen", Name: "Screen", Icon: "mdi:monitor"},
		SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness},
	}
	h := time.Now().Hour()
	if err := config.Set().Screen().Night(fmt.Sprintf("%d-%d", (h+23)%24, (h+2)%24)); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Screen().NightLight(false); err != nil {
		t.Fatal(err)
	}
	d.touchedAt = time.Now().Add(-time.Hour)
	d.on, d.nightDark, d.ceiling = false, true, 100

	if err := libraryShow(t, d, "playlists"); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	on, dark, night, asked := d.on, d.nightDark, d.dashNight, d.askedUp(time.Now())
	d.mu.Unlock()
	if !on || dark || !night || !asked {
		t.Fatalf("on %v, dark %v, over the night %v, held %v", on, dark, night, asked)
	}
	d.night(time.Now(), true, d.view)
	if d.nightDark || !d.on {
		t.Errorf("the night put the screen out under the library")
	}

	d.closeDashboard()
	d.night(time.Now(), true, d.view)
	if !d.nightDark {
		t.Errorf("the screen stayed lit after the library went")
	}
}
