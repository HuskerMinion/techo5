//go:build !dot

package display

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// The star on the Show's Now Playing and music strip and on the Spot's music face shows and toggles
// Music Assistant's favorite for the track playing (#1120). When the track changes, this device's Music
// Assistant queue is asked what it plays, and when that is the track the page names, the library is
// asked whether it is a favorite: the queue's own copy of the item says what it was when it was queued,
// and nothing for a service's track (Plex, Spotify) that the library holds. Two requests a track, on a
// goroutine of their own; a frame only reads the answer. A filled star then removes the favorite and an
// empty one adds it, both through the same Music Assistant user the answer was for.
//
// Without Music Assistant on the device, for a player followed from another room, and for anything the
// queue does not name, the star is as it was: filled once pressed for the track, a press saving it again.

// maStarState is what Music Assistant said about the track key.
type maStarState struct {
	mu  sync.Mutex
	key string
	// known is whether Music Assistant plays the track key names on this device's queue; fav whether it
	// is one of the library's favorites; uri and kind the queue item's address and media type.
	known     bool
	fav       bool
	uri, kind string
}

var maStar maStarState

// maStarClient is the Music Assistant set up on this device and whether there is one; a variable for
// the tests.
var maStarClient = func() (musicassistant.Client, bool) {
	m := config.Get().MusicAssistant
	return musicassistant.Client{URL: m.URL, Token: m.Token}, m.Set()
}

// maStarQueue is this device's Music Assistant player's queue, empty without one. It asks Home
// Assistant; a variable for the tests.
var maStarQueue = func() string {
	t := dashboard.MusicTarget(home.SpeakerEntity())
	if t == "" {
		t = home.MusicAssistantPlayer()
	}
	if t == "" {
		return ""
	}
	return dashboard.MusicQueue(t)
}

// maStarRetry is how long an ask waits before asking again when the queue does not yet name the track
// the page names (the page and the queue can change a moment apart), and maStarTries how many times it
// asks in all.
var maStarRetry = 3 * time.Second

const maStarTries = 3

// maStarNow is whether Music Assistant has the track rd (keyed key) on this device's queue, and if so
// whether it is a favorite. It never waits: for a key not asked about yet it asks on a goroutine and
// wakes the screen when the answer comes, and says not known until then.
func (d *Display) maStarNow(rd home.Radio, key string) (known, fav bool) {
	c, set := maStarClient()
	if !set || rd.Followed || rd.Title == "" || key == "" {
		if rd.Followed {
			// Another room's music: what is kept of the same track here must not answer a press.
			maStar.mu.Lock()
			maStar.key, maStar.known = "", false
			maStar.mu.Unlock()
		}
		return false, false
	}
	maStar.mu.Lock()
	defer maStar.mu.Unlock()
	if maStar.key != key {
		maStar.key, maStar.known, maStar.fav, maStar.uri, maStar.kind = key, false, false, "", ""
		go func() {
			if maStarAsk(c, key, rd.Title) {
				d.wake()
			}
		}()
	}
	return maStar.known, maStar.fav
}

// maStarAsk asks Music Assistant about the track key (titled title) and keeps the answer if the key is
// still the one shown; it reports whether it kept one.
func maStarAsk(c musicassistant.Client, key, title string) bool {
	queue := maStarQueue()
	if queue == "" {
		return false
	}
	for try := 0; try < maStarTries; try++ {
		if try > 0 {
			time.Sleep(maStarRetry)
		}
		maStar.mu.Lock()
		gone := maStar.key != key
		maStar.mu.Unlock()
		if gone {
			return false
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		q, err := c.Now(ctx, queue)
		if err != nil {
			cancel()
			slog.Warn("now playing: the favorite star", "err", err)
			return false
		}
		if !q.Active || q.URI == "" || !spokenNames(q, title) {
			cancel()
			continue
		}
		fav := q.Favorite
		if e, err := c.EntryByURI(ctx, q.URI); err != nil {
			slog.Warn("now playing: the favorite star, the library's item", "err", err)
		} else if e.Usable() {
			fav = e.Favorite
		}
		cancel()
		maStar.mu.Lock()
		defer maStar.mu.Unlock()
		if maStar.key != key {
			return false
		}
		maStar.known, maStar.fav, maStar.uri, maStar.kind = true, fav, q.URI, q.MediaType
		return true
	}
	return false
}

// starless is whether Now Playing has no star: a received track is not a station to save, unless Music
// Assistant has said it is the one playing it here, and then the star is its favorite.
func starless(rd home.Radio, maKnows bool) bool { return rd.Received && !maKnows }

// starPress is what a press on the star does.
type starPress int

const (
	// starSave is the star as it has always been: what plays is saved to the favorites it belongs in.
	starSave starPress = iota
	// starAdd and starRemove add the track to Music Assistant's favorites and take it out.
	starAdd
	starRemove
)

// starChoice is what a press does, by whether Music Assistant's word on the track is known and whether
// it is a favorite.
func starChoice(known, fav bool) starPress {
	switch {
	case !known:
		return starSave
	case fav:
		return starRemove
	default:
		return starAdd
	}
}

// maStarSaveNow is the star's press without Music Assistant's word; a variable for the tests.
var maStarSaveNow = func() error { return home.Get().FavoriteNow() }

// maStarPress is a press on the star for the track key when Music Assistant's word on it is known: the
// favorite added or removed, and the star marked to match. handled is false when the word is not known,
// for the press to save as it always has; on is whether the track is now a favorite. It waits on the
// server, so it is for a goroutine of its own.
func maStarPress(key string) (handled, on bool, err error) {
	c, set := maStarClient()
	maStar.mu.Lock()
	known := set && key != "" && maStar.key == key && maStar.known
	fav, uri, kind := maStar.fav, maStar.uri, maStar.kind
	maStar.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	switch starChoice(known, fav) {
	case starSave:
		return false, false, nil
	case starAdd:
		slog.Info("now playing: adding the track to Music Assistant's favorites", "type", kind)
		if err = c.SetFavorite(ctx, musicassistant.Entry{URI: uri}, kind, true); err != nil {
			// Home Assistant's button for the player may still do it.
			slog.Warn("now playing: adding the favorite through Music Assistant", "err", err)
			err = maStarSaveNow()
		}
	case starRemove:
		slog.Info("now playing: removing the track from Music Assistant's favorites", "type", kind)
		// Removing takes the library's item, which a service's address is not.
		e, lerr := c.EntryByURI(ctx, uri)
		if lerr != nil || !e.Usable() {
			e = musicassistant.Entry{URI: uri}
		}
		if e.MediaType != "" {
			kind = e.MediaType
		}
		err = c.SetFavorite(ctx, e, kind, false)
	}
	if err != nil {
		return true, fav, err
	}
	maStar.mu.Lock()
	if maStar.key == key {
		maStar.fav = !fav
	}
	maStar.mu.Unlock()
	return true, !fav, nil
}

// spokenNames is whether title, what the page shows playing, names the queue's item: its name or the
// queue's name for it, either holding the other (a chapter's title can carry the book's, or the other
// way round), ignoring case.
func spokenNames(q musicassistant.QueueNow, title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	if t == "" {
		return false
	}
	for _, n := range []string{q.Name, q.ItemName} {
		if n = strings.ToLower(strings.TrimSpace(n)); n != "" && (strings.Contains(n, t) || strings.Contains(t, n)) {
			return true
		}
	}
	return false
}
