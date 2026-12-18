//go:build !dot && !spot

package display

import (
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// library_show: Home Assistant puts the music library up, as a card navigating to dashboard.LibraryPath
// does, so a sentence like "show my playlists" goes straight to it (techo5#1078). It opens on the tab
// named, and plays on this device's own player, as a card naming no media player does.

// libShowTabs are the tabs library_show opens on, by the names the docs give them. Search is not one:
// it opens the keyboard, which nobody is at the screen to type on.
var libShowTabs = map[string]int{
	"":           libArtists,
	"artists":    libArtists,
	"albums":     libAlbums,
	"playlists":  libPlaylists,
	"tracks":     libTracks,
	"radio":      libRadio,
	"podcasts":   libPodcasts,
	"audiobooks": libAudiobooks,
	"favorites":  libFavorites,
	"recent":     libRecent,
	"queue":      libQueue,
	"browse":     libBrowse,
}

// libShowTab is the tab library_show's tab argument names: a tab's name, singular or plural, in any
// case; empty is the first tab, Artists.
func libShowTab(name string) (int, bool) {
	name = strings.ToLower(strings.TrimSpace(name))
	if tab, ok := libShowTabs[name]; ok {
		return tab, true
	}
	tab, ok := libShowTabs[name+"s"]
	return tab, ok
}

var (
	errLibraryNoMusicAssistant = errors.New("library: Music Assistant is not set up on this device; give its address and token on the setup page (Sound, Music Assistant)")
	errLibraryNoDashboard      = errors.New("library: the library opens over the drawn or Tessera dashboard; choose one in the Dashboard setting")
)

// libraryAsked is the library_show action: the dashboard up with the library over it, on tab, in place
// of the forecast, the calendar or an add-on's page that has the screen, as the dashboard_show action
// takes theirs. Refused, with nothing on the screen changed, for a tab it doesn't know, without Music
// Assistant set up, or without a dashboard the library is drawn over (the Now Playing page's Library
// button is not there either then). At night it is shown over the night clock and used as a dashboard
// a tap on the night light opened is, and a screen the night put out is lit for it (askedAtNight);
// the night comes back once the library goes.
func (d *Display) libraryAsked(name string) error {
	tab, ok := libShowTab(name)
	if !ok {
		return fmt.Errorf("library: no tab %q: choose artists, albums, playlists, tracks, radio, podcasts, audiobooks, favorites, recent, queue or browse", strings.TrimSpace(name))
	}
	if _, set := libClient(); !set {
		return errLibraryNoMusicAssistant
	}
	if m := dashboard.Get().Mode(); m != config.DashboardDrawn && m != config.DashboardTessera {
		return errLibraryNoDashboard
	}
	if !d.openDashboard() {
		return errLibraryNoDashboard
	}
	now := time.Now()
	d.mu.Lock()
	d.weatherArmed, d.weatherUntil = false, time.Time{}
	d.calUntil, d.calDetail = time.Time{}, nil
	d.dashNight = nightNow(now)
	st, closed := d.standinDropLocked()
	d.mu.Unlock()
	d.standinDropped(st, closed)
	slog.Info("dashboard music library from Home Assistant", "tab", libTypes[tab])
	d.openLibraryOn("", "", true, tab)
	d.askedAtNight(now)
	return nil
}
