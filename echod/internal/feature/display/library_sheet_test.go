//go:build !dot && !spot

package display

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/lib/mdi"
	"github.com/HuskerMinion/techo5/echod/internal/lib/musicassistant"
)

// libNames are made-up names, so a preview looks like a library rather than a list of numbers.
var libNames = []string{"Northern Lights", "Paper Boats", "The Long Road", "Velvet Hours", "Static Bloom",
	"Harbor Songs", "Glass Garden", "Midnight Diner", "Copper Sky", "Low Tide", "Wild Orchard", "Neon Rain",
	"Quiet Engines", "Saltwater", "Golden Hour", "Fable", "Driftwood", "Polaroid Summer", "Blue Atlas", "Ember"}

// libEntries are n made-up items of a media type, each with a picture.
func libEntries(kind string, n int) []musicassistant.Entry {
	out := make([]musicassistant.Entry, n)
	for i := range out {
		e := musicassistant.Entry{ItemID: fmt.Sprint(i), Provider: "library", MediaType: kind,
			URI: fmt.Sprintf("library://%s/%d", kind, i), Name: libNames[i%len(libNames)]}
		if i >= len(libNames) {
			e.Name += fmt.Sprintf(" %d", i/len(libNames)+1)
		}
		e.Artists = []musicassistant.Entry{{Name: "The Example Band"}}
		e.Image = &musicassistant.Image{Type: "thumb", ProxyID: fmt.Sprintf("%s-%d", kind, i)}
		e.Duration, e.TrackNumber, e.Year, e.Owner = 150+i*17, i+1, 2019, "Kitchen"
		out[i] = e
	}
	return out
}

// libSheetWith is a library up on a tab with entries loaded, playing on target.
func libSheetWith(tab int, entries []musicassistant.Entry, target string) librarySheet {
	l := librarySheet{target: target, set: true, base: "http://ma.invalid:8095", tab: tab, lit: -1}
	for i := range l.roots {
		l.roots[i] = newLibPage(i, musicassistant.Entry{})
	}
	p := &l.roots[tab]
	p.loaded = true
	if tab < libSearch {
		p.sections = []libSection{{word: -1, show: libShowGrid, kind: libTypes[tab], entries: entries}}
	}
	return l
}

// libDraw draws the library over the drawn dashboard on r, and gives back its parts.
func libDraw(r *renderer, l librarySheet) ([]mediaZone, image.Rectangle) {
	v := libraryView{sheet: l}
	r.draw(scene{now: time.Date(2026, 11, 8, 20, 15, 0, 0, time.Local), phase: "idle", showDash: true,
		dashMode: config.DashboardDrawn, drawn: fourControls(), dashLibrary: &v})
	r.zmu.Lock()
	defer r.zmu.Unlock()
	return r.libZones, r.libCard
}

func libCount(zones []mediaZone) map[int]int {
	n := map[int]int{}
	for _, z := range zones {
		n[z.kind]++
	}
	return n
}

func libMiddle(z mediaZone) (int, int) {
	return (z.r.Min.X + z.r.Max.X) / 2, (z.r.Min.Y + z.r.Max.Y) / 2
}

func libFind(t *testing.T, zones []mediaZone, kind, index int) mediaZone {
	t.Helper()
	for _, z := range zones {
		if z.kind == kind && (index < 0 || z.index == index) {
			return z
		}
	}
	t.Fatalf("no part %d (%d) in %v", kind, index, libCount(zones))
	return mediaZone{}
}

// noLibrary keeps a test away from any Music Assistant and Home Assistant: no music library is set up,
// no player is found, nothing is this device's, and a play does not leave the library.
func noLibrary(t *testing.T) {
	pc, pf, po, pl, pq, ps := libClient, libFindPlayer, libIsOwn, libLeaveAfter, libQueueOf, libOpenSheet
	libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{}, false }
	libFindPlayer = func(string) string { return "" }
	libIsOwn = func(string) bool { return false }
	libLeaveAfter = func(time.Duration, func()) *time.Timer { return nil }
	libQueueOf = func(string) string { return "" }
	libOpenSheet = func(*Display, string) bool { return false }
	t.Cleanup(func() {
		libClient, libFindPlayer, libIsOwn, libLeaveAfter, libQueueOf, libOpenSheet = pc, pf, po, pl, pq, ps
	})
}

// recordTaps catches what the library asks of Home Assistant.
func recordTaps(t *testing.T) func() []dashboard.Action {
	var mu sync.Mutex
	var asked []dashboard.Action
	prev, prevAfter := sheetTap, libAfter
	sheetTap = func(a dashboard.Action) { mu.Lock(); asked = append(asked, a); mu.Unlock() }
	libAfter = func(_ time.Duration, f func()) *time.Timer { f(); return nil }
	t.Cleanup(func() { sheetTap, libAfter = prev, prevAfter })
	return func() []dashboard.Action {
		mu.Lock()
		defer mu.Unlock()
		return append([]dashboard.Action(nil), asked...)
	}
}

func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatalf("no %s", what)
}

// swapLibFetch has the library's pictures fetched with f for this test. A picture asked for before,
// by this test or an earlier one, may still be on its way and reading libFetch: those are waited for
// before it is changed and again before it is put back.
func swapLibFetch(t *testing.T, f func(context.Context, string) ([]byte, int, error)) {
	t.Helper()
	libPicsSettle(t)
	prev := libFetch
	libFetch = f
	t.Cleanup(func() { libPicsSettle(t); libFetch = prev })
}

// libPicsSettle waits for the shared pictures' fetches under way to end, failed or not.
func libPicsSettle(t *testing.T) {
	t.Helper()
	for end := time.Now().Add(40 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		libPics.mu.Lock()
		waiting := len(libPics.asked)
		libPics.mu.Unlock()
		if waiting == 0 {
			return
		}
	}
	t.Error("the library's pictures were still being fetched after 40 s")
}

// libFakeCovers serves made-up covers, each its own color and pattern, as the proxy would.
func libFakeCovers(t *testing.T) {
	swapLibFetch(t, func(_ context.Context, u string) ([]byte, int, error) {
		h := fnv.New32a()
		h.Write([]byte(u))
		n := h.Sum32()
		a := libHues[n%uint32(len(libHues))]
		b := libHues[(n/8)%uint32(len(libHues))]
		img := image.NewRGBA(image.Rect(0, 0, 256, 256))
		light := color.RGBA{250, 245, 235, 255}
		cx, cy, rad := float64(70+int(n%120)), float64(60+int(n/7%140)), float64(30+int(n/5%60))
		for y := 0; y < 256; y++ {
			for x := 0; x < 256; x++ {
				c := lerp(lerp(a, color.RGBA{20, 20, 30, 255}, 0.35), b, float64(x+y)/512)
				// A disc, or bands, softened at their edges, so one cover is not another in another color.
				var f float64
				if n%3 != 1 {
					f = min(max(rad-math.Hypot(float64(x)-cx, float64(y)-cy), 0), 1.5) / 1.5
				} else {
					f = (math.Sin(float64(y+int(n%40))/float64(8+n%10)) + 1) / 2
					f = min(max((f-0.6)*6, 0), 1)
				}
				img.SetRGBA(x, y, lerp(c, light, 0.5*f))
			}
		}
		var buf bytes.Buffer
		png.Encode(&buf, img)
		return buf.Bytes(), http.StatusOK, nil
	})
}

// libWaitCovers waits for the covers asked for to come.
func libWaitCovers() {
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		libPics.mu.Lock()
		waiting := len(libPics.asked)
		libPics.mu.Unlock()
		if waiting == 0 {
			return
		}
	}
}

// Every tab, an album, an artist and a search's findings draw on the Show 5 and the Show 8 with their
// parts on the page: the tabs and Done along the top, four covers abreast on the Show 5 and five on the
// Show 8, an opened page's Back, Play and Shuffle, an artist's albums and a search's findings in rows
// that scroll along. With SHOW_PREVIEW set, each is written there, with made-up covers.
func TestTheLibraryPageLaysOutItsParts(t *testing.T) {
	for _, icon := range []string{"chevron-left", "shuffle-variant", "magnify", "account-music", "album",
		"playlist-music", "radio", "music-note", "bookshelf", "play", "alert-circle-outline", "check", "check-circle",
		"book-multiple", "book-open-variant", "podcast", "rewind-30", "fast-forward-30"} {
		if _, ok := mdi.Rune(icon); !ok {
			t.Errorf("no icon %q", icon)
		}
	}
	for _, icon := range libMenuIcons {
		if _, ok := mdi.Rune(icon); !ok {
			t.Errorf("no icon %q", icon)
		}
	}
	dir := os.Getenv("SHOW_PREVIEW")
	if dir != "" {
		libFakeCovers(t)
	}
	tracks := libEntries("track", 14)
	for i := range tracks {
		tracks[i].Album = &musicassistant.Entry{Name: "Velvet Hours"}
	}
	album := libSheetWith(libAlbums, libEntries("album", 30), "media_player.ma_kitchen")
	opened := newLibPage(libAlbum, libEntries("album", 4)[3])
	opened.loaded = true
	opened.sections = []libSection{{word: -1, show: libShowTracks, kind: "track", entries: tracks}}
	album.stack = []libPage{opened}
	playlist := libSheetWith(libPlaylists, libEntries("playlist", 9), "media_player.ma_kitchen")
	pl := newLibPage(libPlaylist, libEntries("playlist", 2)[1])
	pl.loaded = true
	pl.sections = []libSection{{word: -1, show: libShowTracks, kind: "track", entries: tracks}}
	playlist.stack = []libPage{pl}
	artist := newLibPage(libArtist, libEntries("artist", 6)[5])
	artist.loaded = true
	artist.sections = []libSection{{word: libAlbums, show: libShowRow, kind: "album", entries: libEntries("album", 8)},
		{word: libWordTopTracks, show: libShowTracks, kind: "track", entries: tracks[:6]}}
	artistSheet := libSheetWith(libArtists, libEntries("artist", 40), "media_player.ma_kitchen")
	artistSheet.stack = []libPage{artist}
	search := libSheetWith(libSearch, nil, "media_player.ma_kitchen")
	search.roots[libSearch].query = "harbor"
	search.roots[libSearch].sections = []libSection{
		{word: libArtists, show: libShowRow, kind: "artist", entries: libEntries("artist", 7)},
		{word: libAlbums, show: libShowRow, kind: "album", entries: libEntries("album", 3)},
		{word: libTracks, show: libShowTracks, kind: "track", entries: tracks[:4]}}
	noPlayer := artistSheet
	noPlayer.target = ""
	typing := search
	typing.typing, typing.text = true, "harbor"
	emptyRadio := libSheetWith(libRadio, nil, "media_player.ma_kitchen")
	emptyRadio.roots[libRadio].sections = []libSection{{word: -1, show: libShowGrid, kind: "radio"}}
	derived := libSheetWith(libAlbums, libEntries("album", 12), "media_player.ma_kitchen")
	derived.roots[libAlbums].sections[0].derived = true
	held := libSheetWith(libAlbums, libEntries("album", 40), "media_player.ma_kitchen")
	heldAlbum := libEntries("album", 3)[2]
	held.menu = libMenu{open: true, entry: heldAlbum, kind: "album", item: 2, choices: libMenuFor(heldAlbum, "album", false, 0)}
	// The queue tab, with a track three after the one playing held: play from it, move it up, take it
	// out, and unmark it as a favorite.
	queued := libQueueTracks(8)
	queued[3].Favorite = true
	queue := libSheetWith(libQueue, nil, "media_player.ma_kitchen")
	queue.roots[libQueue].queue = "up0a1b2c3d"
	queue.roots[libQueue].sections = []libSection{{word: -1, show: libShowTracks, kind: "track", entries: queued}}
	queueHeld := queue
	queueHeld.menu = libMenu{open: true, entry: queued[3], kind: "track", item: 3, choices: libMenuFor(queued[3], "track", true, 3),
		queue: "up0a1b2c3d", page: queue.roots[libQueue].id, pos: 3}
	// The audiobooks: a book part way and one finished in the Continue listening row, over a grid with a
	// series folded into one tile; a book's page with where it was left and its details over its
	// chapters; a podcast's episodes, one started and one played; an episode's page and its sheet.
	books := libBooks(9)
	listening := libSheetWith(libAudiobooks, nil, "media_player.ma_kitchen")
	listening.roots[libAudiobooks].sections = []libSection{
		{word: libWordContinue, show: libShowRow, kind: "audiobook", entries: books[:1], resume: true},
		{word: -1, show: libShowGrid, kind: "audiobook", entries: append([]musicassistant.Entry{libSeriesOf("The Long Road", books[4:8])}, books[:4]...)}}
	bookPage := newLibPage(libAudiobook, books[0])
	bookPage.entry.Narrators, bookPage.entry.Publisher, bookPage.entry.Year = []string{"Ned Reader"}, "Harbor House", 2021
	bookPage.entry.Description = "A lighthouse keeper finds a map in the lamp room and follows it down the coast.\nThe second book of the series."
	bookPage.loaded = true
	var chapters []musicassistant.Entry
	for i := range 8 {
		chapters = append(chapters, musicassistant.ChapterEntry(books[0], musicassistant.Chapter{Position: i, Name: fmt.Sprintf("Chapter %d", i+1), Start: float64(i * 450), End: float64(i*450 + 450)}))
	}
	bookPage.sections = []libSection{{word: -1, show: libShowTracks, kind: "chapter", entries: chapters}}
	bookSheet := libSheetWith(libAudiobooks, books, "media_player.ma_kitchen")
	bookSheet.stack = []libPage{bookPage}
	episodes := libEntries("podcast_episode", 6)
	for i := range episodes {
		episodes[i].Artists, episodes[i].Duration = nil, 1800+i*120
	}
	episodes[0].ResumeMS, episodes[1].FullyPlayed = 600_000, true
	podPage := newLibPage(libPodcast, libEntries("podcast", 1)[0])
	podPage.loaded = true
	podPage.sections = []libSection{{word: -1, show: libShowTracks, kind: "podcast_episode", entries: episodes}}
	podSheet := libSheetWith(libPodcasts, libEntries("podcast", 6), "media_player.ma_kitchen")
	podSheet.stack = []libPage{podPage}
	epPage := newLibPage(libEpisode, episodes[0])
	epPage.loaded = true
	epPage.entry.Publisher, epPage.entry.Year = "Harbor Radio", 2026
	epPage.entry.Description = "This week: how a harbor town keeps its lights on through the winter storms, and a visit to the last ferry pilot on the coast."
	epSheet := podSheet
	epSheet.stack = []libPage{podPage, epPage}
	epHeld := podSheet
	epHeld.menu = libMenu{open: true, entry: episodes[0], kind: "podcast_episode", item: 0, choices: libMenuFor(episodes[0], "podcast_episode", false, 0)}

	playingSheet := libSheetWith(libArtists, libEntries("artist", 40), "media_player.ma_kitchen")
	playingSheet.playing = true

	for _, size := range []image.Point{{showWide, showHigh}, {show8Wide, show8High}} {
		for _, c := range []struct {
			name  string
			sheet librarySheet
			want  map[int]int // at least as many of each part
		}{
			{"artists", libSheetWith(libArtists, libEntries("artist", 40), "media_player.ma_kitchen"), map[int]int{libPartTab: libTabs, libPartDone: 1, libPartItem: 4, libPartContent: 1}},
			{"artists-playing", playingSheet, map[int]int{libPartTab: libTabs, libPartDone: 1, libPartNowPlaying: 1}},
			{"albums", libSheetWith(libAlbums, libEntries("album", 40), "media_player.ma_kitchen"), map[int]int{libPartTab: libTabs, libPartItem: 4}},
			{"playlists", libSheetWith(libPlaylists, libEntries("playlist", 9), "media_player.ma_kitchen"), map[int]int{libPartItem: 4}},
			{"tracks", libSheetWith(libTracks, tracks, "media_player.ma_kitchen"), map[int]int{libPartItem: 4}},
			{"radio", libSheetWith(libRadio, libEntries("radio", 10), "media_player.ma_kitchen"), map[int]int{libPartItem: 4}},
			{"album-page", album, map[int]int{libPartBack: 1, libPartPlay: 1, libPartShuffle: 1, libPartDone: 1, libPartItem: 1}},
			{"playlist-page", playlist, map[int]int{libPartBack: 1, libPartPlay: 1, libPartShuffle: 1, libPartItem: 1}},
			{"artist-page", artistSheet, map[int]int{libPartBack: 1, libPartPlay: 1, libPartShuffle: 1, libPartRow: 1}},
			{"artist-no-player", noPlayer, map[int]int{libPartBack: 1, libPartDone: 1}},
			{"search", search, map[int]int{libPartTab: libTabs, libPartField: 1, libPartRow: 1, libPartItem: 4}},
			{"radio-empty", emptyRadio, map[int]int{libPartGoSearch: 1}},
			{"albums-from-tracks", derived, map[int]int{libPartItem: 4}},
			{"not-set-up", librarySheet{}, map[int]int{libPartDone: 1}},
			{"keyboard", typing, map[int]int{}},
			{"menu", held, map[int]int{libPartMenu: libMenuChoices, libPartMenuOut: 1}},
			{"queue", queue, map[int]int{libPartTab: libTabs, libPartItem: 4}},
			{"queue-menu", queueHeld, map[int]int{libPartMenu: 4, libPartMenuOut: 1}},
			{"audiobooks", listening, map[int]int{libPartTab: libTabs, libPartRow: 1, libPartItem: 1, libPartSort: 1}},
			{"audiobook-page", bookSheet, map[int]int{libPartBack: 1, libPartPlay: 1, libPartShuffle: 1, libPartItem: 1}},
			{"podcast-page", podSheet, map[int]int{libPartBack: 1, libPartPlay: 1, libPartItem: 3}},
			{"episode-page", epSheet, map[int]int{libPartBack: 1, libPartPlay: 1, libPartShuffle: 1}},
			{"episode-menu", epHeld, map[int]int{libPartMenu: 5, libPartMenuOut: 1}},
		} {
			img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
			r := newRenderer(img)
			zones, card := libDraw(r, c.sheet)
			if dir != "" {
				libWaitCovers()
				zones, card = libDraw(r, c.sheet)
			}
			name := fmt.Sprintf("%s %dx%d", c.name, size.X, size.Y)
			count := libCount(zones)
			for kind, n := range c.want {
				if count[kind] < n {
					t.Errorf("%s: %d of part %d, want %d or more (%v)", name, count[kind], kind, n, count)
				}
			}
			if c.name != "artists-playing" && count[libPartNowPlaying] != 0 {
				t.Errorf("%s: a button for Now Playing with nothing playing", name)
			}
			if c.name == "artist-no-player" && (count[libPartPlay] != 0 || count[libPartShuffle] != 0) {
				t.Errorf("%s: Play or Shuffle can be tapped with nothing to play on", name)
			}
			if c.name == "keyboard" && (len(zones) != 0 || card != img.Bounds()) {
				t.Errorf("%s: parts %v on %v, want the whole screen the keyboard's", name, count, card)
			}
			for _, z := range zones {
				if !z.r.In(card) || !z.r.In(img.Bounds()) {
					t.Errorf("%s: part %d at %v off the page %v", name, z.kind, z.r, card)
				}
			}
			if c.name == "artists" || c.name == "albums" {
				// The first row of covers: four abreast on the Show 5, five on the Show 8.
				want, top := map[int]int{showWide: 4, show8Wide: 5}[size.X], -1
				n := 0
				for _, z := range zones {
					if z.kind == libPartItem && (top < 0 || z.r.Min.Y == top) {
						top = z.r.Min.Y
						n++
					}
				}
				if n != want {
					t.Errorf("%s: %d covers abreast, want %d", name, n, want)
				}
			}
			for i := 0; i < libTabs && c.want[libPartTab] > 0; i++ {
				x, y := libMiddle(libFind(t, zones, libPartTab, i))
				if z, _, _ := r.libraryAt(x, y); z.kind != libPartTab || z.index != i {
					t.Errorf("%s: tab %d is found as %+v", name, i, z)
				}
			}
			if dir != "" {
				f, err := os.Create(filepath.Join(dir, fmt.Sprintf("library-%s-%dx%d.png", c.name, size.X, size.Y)))
				if err != nil {
					t.Fatal(err)
				}
				png.Encode(f, img)
				f.Close()
			}
		}
	}
}

// A tap on a tab shows it; on an album, its page; Back goes back to the tab where it was scrolled.
// Play and Shuffle play the album on the library's player, replacing what was queued, with the shuffle
// set first (through Home Assistant when Music Assistant has no queue to name); a track plays at a tap
// and is lit. Done puts the library away.
func TestTheLibrarysTaps(t *testing.T) {
	noLibrary(t)
	asked := recordTaps(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	sheet := libSheetWith(libAlbums, libEntries("album", 40), "media_player.ma_kitchen")
	sheet.roots[libAlbums].scroll = 150
	setLibUp(d, &sheet)
	draw := func() []mediaZone {
		zones, _ := libDraw(r, d.libraryViewNow().sheet)
		return zones
	}
	tap := func(z mediaZone) { d.libraryTap(libMiddle(z)) }

	zones := draw()
	first := libFind(t, zones, libPartItem, -1)
	tap(first)
	if l := d.libraryViewNow().sheet; len(l.stack) != 1 || l.stack[0].what != libAlbum || l.stack[0].entry.URI != sheet.roots[libAlbums].sections[0].entries[first.index].URI {
		t.Fatalf("a tap on an album opened %+v", l.stack)
	}
	d.editLibrary(func(n *librarySheet) {
		p := n.current()
		p.loaded, p.loading = true, false
		p.sections = []libSection{{word: -1, show: libShowTracks, kind: "track", entries: libEntries("track", 5)}}
	})
	zones = draw()
	album := d.libraryViewNow().sheet.current().entry.URI
	tap(libFind(t, zones, libPartPlay, -1))
	waitUntil(t, "Play's two calls", func() bool { return len(asked()) == 2 })
	if !d.libraryViewNow().sheet.isLit(libLitPlay) {
		t.Error("Play is not lit after a tap")
	}
	tap(libFind(t, zones, libPartShuffle, -1))
	waitUntil(t, "Shuffle's two calls", func() bool { return len(asked()) == 4 })
	tap(libFind(t, zones, libPartItem, 2))
	waitUntil(t, "the track's calls", func() bool { return len(asked()) == 6 })
	if !d.libraryViewNow().sheet.isLit(2) {
		t.Error("the track tapped is not lit")
	}
	want := []dashboard.Action{
		{Entity: "media_player.ma_kitchen", Service: "media_player.shuffle_set", Data: map[string]any{"shuffle": false}},
		{Entity: "media_player.ma_kitchen", Service: "music_assistant.play_media", Data: map[string]any{"media_id": album, "media_type": "album", "enqueue": "replace"}},
		{Entity: "media_player.ma_kitchen", Service: "media_player.shuffle_set", Data: map[string]any{"shuffle": true}},
		{Entity: "media_player.ma_kitchen", Service: "music_assistant.play_media", Data: map[string]any{"media_id": album, "media_type": "album", "enqueue": "replace"}},
		// A track plays on through the rest of its list, in order.
		{Entity: "media_player.ma_kitchen", Service: "media_player.shuffle_set", Data: map[string]any{"shuffle": false}},
		{Entity: "media_player.ma_kitchen", Service: "music_assistant.play_media", Data: map[string]any{"media_id": []string{"library://track/2", "library://track/3", "library://track/4"}, "media_type": "track", "enqueue": "replace"}},
	}
	if got := fmt.Sprint(asked()); got != fmt.Sprint(want) {
		t.Errorf("asked\n%s\nwant\n%s", got, fmt.Sprint(want))
	}

	tap(libFind(t, zones, libPartBack, -1))
	if l := d.libraryViewNow().sheet; len(l.stack) != 0 || l.tab != libAlbums || l.current().scroll != 150 {
		t.Errorf("Back left the library on %d pages up, tab %d, scrolled %d", len(l.stack), l.tab, l.current().scroll)
	}
	zones = draw()
	tap(libFind(t, zones, libPartTab, libRadio))
	if l := d.libraryViewNow().sheet; l.tab != libRadio {
		t.Errorf("a tap on Radio left the library on tab %d", l.tab)
	}
	zones = draw()
	tap(libFind(t, zones, libPartDone, -1))
	if d.libraryViewNow() != nil {
		t.Error("Done left the library up")
	}
}

func TestATrackTapInSearchPlaysOnlyTheHit(t *testing.T) {
	noLibrary(t)
	asked := recordTaps(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	const target = "media_player.ma_kitchen"
	tracks := libEntries("track", 3)
	sheet := libSheetWith(libSearch, nil, target)
	search := &sheet.roots[libSearch]
	search.query = "harbor"
	search.sections = []libSection{{word: libTracks, show: libShowTracks, kind: "track", entries: tracks}}
	setLibUp(d, &sheet)

	zones, _ := libDraw(r, sheet)
	d.libraryTap(libMiddle(libFind(t, zones, libPartItem, 1)))
	waitUntil(t, "the search hit to play", func() bool { return len(asked()) > 0 })
	want := []dashboard.Action{{Entity: target, Service: "music_assistant.play_media",
		Data: map[string]any{"media_id": tracks[1].URI, "media_type": "track", "enqueue": libEnqueueReplace}}}
	if got := asked(); !reflect.DeepEqual(got, want) {
		t.Errorf("asked %v, want %v", got, want)
	}
}

// With something playing, the library's bar has a button back to Now Playing: it puts the library and the
// dashboard away and brings the page back, even one put away for the track.
func TestTheLibraryGoesBackToNowPlaying(t *testing.T) {
	noLibrary(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	d.dash, d.away, d.awayTrack = true, true, "Take It Easy"
	d.musicPendingStart(false) // something is playing, as nowPlaying sees it
	sheet := libSheetWith(libArtists, libEntries("artist", 8), "media_player.ma_kitchen")
	setLibUp(d, &sheet)
	if v := d.libraryViewNow(); v == nil || !v.sheet.playing {
		t.Fatalf("the library does not know music is playing: %+v", v)
	}
	zones, _ := libDraw(r, d.libraryViewNow().sheet)
	d.libraryTap(libMiddle(libFind(t, zones, libPartNowPlaying, -1)))
	if d.libraryViewNow() != nil {
		t.Error("the library is still up")
	}
	d.mu.Lock()
	dash, away := d.dash, d.away
	d.mu.Unlock()
	if dash || away {
		t.Errorf("dashboard up %v, Now Playing put away %v", dash, away)
	}
}

// After a play the library goes: for this device's Now Playing page when the music plays here (the
// dashboard put away, and the page brought back even if it was put away for an earlier track), for the
// media sheet it came from when it plays on another speaker, and simply when it came from a card with
// no player.
func TestTheLibraryLeavesAfterAPlay(t *testing.T) {
	noLibrary(t)
	recordTaps(t)
	var leave func()
	libLeaveAfter = func(_ time.Duration, f func()) *time.Timer { leave = f; return nil }
	var sheetFor []string
	libOpenSheet = func(_ *Display, entity string) bool { sheetFor = append(sheetFor, entity); return true }
	for _, c := range []struct {
		name, target, from string
		own                bool
		wantSheet          string
	}{
		{"this device", "media_player.ma_echo_show", "", true, ""},
		{"another speaker", "media_player.ma_kitchen", "media_player.sonos_kitchen", false, "media_player.sonos_kitchen"},
		{"a card with no player", "media_player.ma_kitchen", "", false, ""},
	} {
		libIsOwn = func(target string) bool { return c.own && target == c.target }
		sheetFor, leave = nil, nil
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		d := &Display{r: r, poke: make(chan struct{}, 1)}
		d.dash, d.away = true, true
		sheet := libSheetWith(libTracks, libEntries("track", 8), c.target)
		sheet.from = c.from
		setLibUp(d, &sheet)
		zones, _ := libDraw(r, sheet)
		d.libraryTap(libMiddle(libFind(t, zones, libPartItem, 0)))
		if d.libraryViewNow() == nil || leave == nil {
			t.Fatalf("%s: the library went before the tap was seen", c.name)
		}
		leave()
		if d.libraryViewNow() != nil {
			t.Errorf("%s: the library is still up", c.name)
		}
		if d.dash == c.own || d.away == c.own {
			t.Errorf("%s: dashboard up %v, Now Playing put away %v", c.name, d.dash, d.away)
		}
		// The page is held up for the stream when it plays here, so the clock does not show first.
		if pending, fresh := d.musicPending(); pending != c.own || fresh != c.own {
			t.Errorf("%s: page held for the stream %v (fresh %v), want %v", c.name, pending, fresh, c.own)
		}
		if got := strings.Join(sheetFor, ","); got != c.wantSheet {
			t.Errorf("%s: media sheet opened for %q, want %q", c.name, got, c.wantSheet)
		}
	}
}

// With Music Assistant set up and a queue to name, the shuffle is set through Music Assistant's own
// player_queues/shuffle and the play goes to it too, saying shuffled or not, since Music Assistant
// switches the shuffle off again for an album otherwise (#762); Home Assistant's shuffle_set is not
// asked. A server that refuses the play leaves it to Home Assistant, and one that refuses the shuffle
// leaves both to Home Assistant.
func TestTheLibraryShufflesThroughMusicAssistant(t *testing.T) {
	noLibrary(t)
	var mu sync.Mutex
	var events []string
	refuse := map[string]bool{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		if body.Command == "player_queues/play_media" {
			events = append(events, fmt.Sprintf("ma %s %v %v %v %v", body.Command, body.Args["queue_id"], body.Args["media"], body.Args["option"], body.Args["shuffle"]))
		} else {
			events = append(events, fmt.Sprintf("ma %s %v %v", body.Command, body.Args["queue_id"], body.Args["shuffle_enabled"]))
		}
		no := refuse[body.Command]
		mu.Unlock()
		if no {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		w.Write([]byte(`null`))
	}))
	defer srv.Close()
	libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{URL: srv.URL, Token: "tok"}, true }
	libQueueOf = func(string) string { return "up0a1b2c3d" }
	prev, prevAfter := sheetTap, libAfter
	sheetTap = func(a dashboard.Action) {
		mu.Lock()
		events = append(events, "ha "+a.Service)
		mu.Unlock()
	}
	libAfter = func(_ time.Duration, f func()) *time.Timer { f(); return nil }
	t.Cleanup(func() { sheetTap, libAfter = prev, prevAfter })
	got := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(events, "; ") }

	d := &Display{poke: make(chan struct{}, 1)}
	album := libEntries("album", 1)[0]
	d.libPlay("media_player.ma_kitchen", album, "album", true, libEnqueueReplace)
	waitUntil(t, "a play", func() bool { return strings.Contains(got(), "play_media") })
	want := fmt.Sprintf("ma player_queues/shuffle up0a1b2c3d true; ma player_queues/play_media up0a1b2c3d %s replace true", album.URI)
	if got() != want {
		t.Errorf("asked %q, want %q", got(), want)
	}

	mu.Lock()
	events, refuse = nil, map[string]bool{"player_queues/play_media": true}
	mu.Unlock()
	d.libPlay("media_player.ma_kitchen", album, "album", true, libEnqueueReplace)
	waitUntil(t, "a play", func() bool { return strings.Contains(got(), "ha music_assistant.play_media") })
	want = fmt.Sprintf("ma player_queues/shuffle up0a1b2c3d true; ma player_queues/play_media up0a1b2c3d %s replace true; ha music_assistant.play_media", album.URI)
	if got() != want {
		t.Errorf("play refused, asked %q, want %q", got(), want)
	}

	mu.Lock()
	events, refuse = nil, map[string]bool{"player_queues/shuffle": true, "player_queues/play_media": true}
	mu.Unlock()
	d.libPlay("media_player.ma_kitchen", album, "album", false, libEnqueueReplace)
	waitUntil(t, "a play", func() bool { return strings.Contains(got(), "play_media") })
	if want := "ma player_queues/shuffle up0a1b2c3d false; ha media_player.shuffle_set; ha music_assistant.play_media"; got() != want {
		t.Errorf("refused, asked %q, want %q", got(), want)
	}
}

// A play through Music Assistant that times out may have been taken, only slow to be answered: Home
// Assistant's play is not asked for on top of it, which would play the album again, in order. A play
// Music Assistant refuses still goes to Home Assistant (above).
func TestALibraryPlayThatTimesOutIsNotPlayedAgain(t *testing.T) {
	noLibrary(t)
	var mu sync.Mutex
	var events []string
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Command string `json:"command"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		events = append(events, "ma "+body.Command)
		mu.Unlock()
		if body.Command == "player_queues/play_media" {
			<-release
		}
		w.Write([]byte(`null`))
	}))
	defer srv.Close()
	defer close(release)
	libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{URL: srv.URL, Token: "tok"}, true }
	libQueueOf = func(string) string { return "up0a1b2c3d" }
	prev, prevAfter, prevWait := sheetTap, libAfter, libQueueWait
	sheetTap = func(a dashboard.Action) {
		mu.Lock()
		events = append(events, "ha "+a.Service)
		mu.Unlock()
	}
	libAfter = func(_ time.Duration, f func()) *time.Timer { f(); return nil }
	libQueueWait = 50 * time.Millisecond
	t.Cleanup(func() { sheetTap, libAfter, libQueueWait = prev, prevAfter, prevWait })
	got := func() string { mu.Lock(); defer mu.Unlock(); return strings.Join(events, "; ") }

	if !libQueuePlay("media_player.ma_kitchen", []string{"library://album/1"}, true) {
		t.Fatal("a play that timed out after it was sent is left for Home Assistant to play again")
	}
	d := &Display{poke: make(chan struct{}, 1)}
	album := libEntries("album", 1)[0]
	d.libPlay("media_player.ma_kitchen", album, "album", true, libEnqueueReplace)
	waitUntil(t, "a play", func() bool { return strings.Count(got(), "play_media") >= 2 })
	time.Sleep(4 * libQueueWait)
	if strings.Contains(got(), "ha music_assistant.play_media") {
		t.Errorf("asked %q: Home Assistant played it again after the timeout", got())
	}
}

// A Music Assistant that cannot be reached at all, its connection timing out before the play is sent,
// played nothing: Home Assistant's play is the one that goes.
func TestALibraryPlayThatNeverWentFallsBack(t *testing.T) {
	noLibrary(t)
	// TEST-NET-1: never answers, so the connection is still being made when the wait runs out (or is
	// refused at once where the network says so): either way the play never went.
	libClient = func() (musicassistant.Client, bool) {
		return musicassistant.Client{URL: "http://192.0.2.1:8095", Token: "tok"}, true
	}
	libQueueOf = func(string) string { return "up0a1b2c3d" }
	prevWait := libQueueWait
	libQueueWait = 100 * time.Millisecond
	t.Cleanup(func() { libQueueWait = prevWait })
	if libQueuePlay("media_player.ma_kitchen", []string{"library://album/1"}, true) {
		t.Fatal("a play that never reached Music Assistant was taken as played")
	}
	// The rule itself: a timeout counts only once the play went.
	for _, err := range []error{context.DeadlineExceeded, fmt.Errorf("music assistant did not answer: %w", context.DeadlineExceeded)} {
		if libTakenAsPlayed(err, false) || !libTakenAsPlayed(err, true) {
			t.Errorf("%v: taken unsent %v, sent %v", err, libTakenAsPlayed(err, false), libTakenAsPlayed(err, true))
		}
	}
	if libTakenAsPlayed(errors.New("music assistant answered 403 Forbidden"), true) {
		t.Error("a refusal was taken as played")
	}
}

// Play next and Add to queue only append to what is queued: the play goes out with that enqueue mode,
// no shuffle is asked for even for a whole album, what is now playing is not marked as replaced, and
// the library stays up so more can be added. Play still replaces and leaves.
func TestQueueingFromTheLibraryOnlyAppends(t *testing.T) {
	noLibrary(t)
	var mu sync.Mutex
	var plays []map[string]any
	var services []string
	prev, prevLeave := sheetTap, libLeaveAfter
	sheetTap = func(a dashboard.Action) {
		mu.Lock()
		defer mu.Unlock()
		services = append(services, a.Service)
		if a.Service == "music_assistant.play_media" {
			plays = append(plays, a.Data)
		}
	}
	left := 0
	libLeaveAfter = func(_ time.Duration, f func()) *time.Timer { left++; return nil }
	t.Cleanup(func() { sheetTap, libLeaveAfter = prev, prevLeave })

	const target = "media_player.ma_kitchen"
	for _, mode := range []string{libEnqueueNext, libEnqueueAdd} {
		mu.Lock()
		plays, services = nil, nil
		mu.Unlock()
		putOn.Delete(target)
		left = 0

		d := &Display{poke: make(chan struct{}, 1)}
		sheet := libSheetWith(libAlbums, nil, target)
		setLibUp(d, &sheet)
		album := libEntries("album", 1)[0]
		d.libPlayTapped(&sheet, album, "album", true, 0, mode)

		mu.Lock()
		if len(plays) != 1 || plays[0]["enqueue"] != mode {
			t.Errorf("%s: plays %v, want one with enqueue %q", mode, plays, mode)
		}
		for _, s := range services {
			if s == "media_player.shuffle_set" {
				t.Errorf("%s: a shuffle was asked for while only queueing", mode)
			}
		}
		mu.Unlock()
		if _, on := putOn.Load(target); on {
			t.Errorf("%s: what is playing was marked as replaced", mode)
		}
		if left != 0 {
			t.Errorf("%s: the library left after queueing", mode)
		}
		if libUp(d) == nil {
			t.Errorf("%s: the library was put away", mode)
		}
	}

	// Play replaces: it marks what is on and leaves.
	putOn.Delete(target)
	left = 0
	d := &Display{poke: make(chan struct{}, 1)}
	sheet := libSheetWith(libTracks, nil, target)
	setLibUp(d, &sheet)
	track := libEntries("track", 1)[0]
	d.libPlayTapped(&sheet, track, "track", false, 0, libEnqueueReplace)
	if on, _ := putOn.Load(target); on != track.URI {
		t.Errorf("Play did not mark %q as on (got %v)", track.URI, on)
	}
	if left != 1 {
		t.Errorf("Play did not leave the library (left %d)", left)
	}
}

// Every language has every library word: a word added to one and missed in another would end a
// library drawn in that language with an index out of range.
func TestEveryLanguageHasEveryLibraryWord(t *testing.T) {
	want := len(libWords[""])
	if want != libWordLast+1 {
		t.Errorf("English has %d words, but the last word is number %d", want, libWordLast)
	}
	for lang, w := range libWords {
		if len(w) != want {
			t.Errorf("%q has %d library words, English %d", lang, len(w), want)
		}
	}
}

// A finger held on an album opens its action sheet over the page: the album lit under it, the sheet's
// three choices and the rest of the screen the only parts. Play next from it puts the album after
// what is playing and leaves the library up. A tap off the choices puts the sheet away, playing nothing.
func TestAHeldItemOpensItsActionSheet(t *testing.T) {
	noLibrary(t)
	asked := recordTaps(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	albums := libEntries("album", 12)
	sheet := libSheetWith(libAlbums, albums, "media_player.ma_kitchen")
	setLibUp(d, &sheet)
	zones, _ := libDraw(r, sheet)
	if !d.libraryHold(libMiddle(libFind(t, zones, libPartItem, 2))) {
		t.Fatal("a held album did not open its action sheet")
	}
	m := libUp(d).menu
	if !m.open || m.entry.URI != albums[2].URI || m.kind != "album" || m.item != 2 {
		t.Fatalf("the sheet is for %+v, want album 2", m)
	}
	if !libUp(d).isLit(2) {
		t.Error("the held album is not drawn lit under its sheet")
	}

	zones, _ = libDraw(r, *libUp(d))
	count := libCount(zones)
	if count[libPartMenu] != libMenuChoices || count[libPartMenuOut] != 1 || len(zones) != libMenuChoices+1 {
		t.Fatalf("with the sheet up the parts are %v, want only its %d choices and the rest", count, libMenuChoices)
	}
	// Where Done is, and the corners, are off the sheet while it is up.
	for _, pt := range []image.Point{{r.w - r.s(20), r.s(20)}, {r.s(10), r.h - r.s(10)}} {
		if z, _, _ := r.libraryAt(pt.X, pt.Y); z.kind != libPartMenuOut {
			t.Errorf("%v is %+v, want off the sheet", pt, z)
		}
	}

	d.libraryTap(libMiddle(libFind(t, zones, libPartMenu, libMenuNext)))
	got := asked()
	if len(got) != 1 || got[0].Service != "music_assistant.play_media" || got[0].Data["enqueue"] != libEnqueueNext ||
		got[0].Data["media_id"] != albums[2].URI {
		t.Errorf("Play next asked %+v, want the album played next", got)
	}
	if libUp(d) == nil || libUp(d).menu.open {
		t.Error("after Play next the library should still be up, with the sheet put away")
	}

	// Held again, then a tap off the choices: put away, nothing played.
	zones, _ = libDraw(r, *libUp(d))
	if !d.libraryHold(libMiddle(libFind(t, zones, libPartItem, 2))) {
		t.Fatal("the album held again did not open its sheet")
	}
	libDraw(r, *libUp(d))
	d.libraryTap(r.s(10), r.h-r.s(10))
	if n := len(asked()); n != 1 {
		t.Errorf("a tap off the sheet played something: %+v", asked())
	}
	if libUp(d).menu.open {
		t.Error("a tap off the sheet left it up")
	}
}

// A held station only plays, as a tap on it does; a held part that is not an item (a tab) is left to
// its tap; and with no player there is nothing to queue on. None of them opens the sheet.
func TestOnlyPlayableItemsOpenTheActionSheet(t *testing.T) {
	noLibrary(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}

	radio := libSheetWith(libRadio, libEntries("radio", 6), "media_player.ma_kitchen")
	setLibUp(d, &radio)
	zones, _ := libDraw(r, radio)
	if d.libraryHold(libMiddle(libFind(t, zones, libPartItem, 0))) {
		t.Error("a held station opened the sheet")
	}
	if d.libraryHold(libMiddle(libFind(t, zones, libPartTab, libAlbums))) {
		t.Error("a held tab opened the sheet")
	}

	noPlayer := libSheetWith(libAlbums, libEntries("album", 6), "")
	setLibUp(d, &noPlayer)
	zones, _ = libDraw(r, noPlayer)
	if d.libraryHold(libMiddle(libFind(t, zones, libPartItem, 0))) {
		t.Error("with no player the sheet opened")
	}
	if libUp(d).menu.open {
		t.Error("the sheet is open")
	}
}

// The search's field opens the keyboard with what was searched for last; typing and Search searches
// for it, on the search tab; Cancel puts the keyboard away.
func TestTheLibrarysSearchTypes(t *testing.T) {
	noLibrary(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	sheet := libSheetWith(libSearch, nil, "media_player.ma_kitchen")
	setLibUp(d, &sheet)
	zones, _ := libDraw(r, sheet)
	d.libraryTap(libMiddle(libFind(t, zones, libPartField, -1)))
	if !d.libraryViewNow().sheet.typing {
		t.Fatal("the field did not open the keyboard")
	}
	for _, k := range []string{"shift", "e", "a", "g", "backspace", "g", "space", "l"} {
		d.libraryKey(k)
	}
	if l := d.libraryViewNow().sheet; l.text != "Eag l" {
		t.Errorf("typed %q", l.text)
	}
	d.libraryKey("join")
	l := d.libraryViewNow().sheet
	if l.typing || l.tab != libSearch || l.roots[libSearch].query != "Eag l" {
		t.Errorf("Search left typing %v, tab %d, query %q", l.typing, l.tab, l.roots[libSearch].query)
	}
	d.editLibrary(func(n *librarySheet) { n.typing = true })
	d.libraryKey("cancel")
	if d.libraryViewNow().sheet.typing {
		t.Error("Cancel left the keyboard up")
	}
}

// libDragBy is a finger coming down at from, moving by dx, dy in steps, and lifting.
func libDragBy(d *Display, from image.Point, dx, dy int) bool {
	d.libDragStart(from.X, from.Y)
	for i := 1; i <= 4; i++ {
		d.libDragMove(from.X+dx*i/4, from.Y+dy*i/4)
	}
	return d.libraryDragEnd()
}

// A finger dragged up the grid scrolls it, and not past either end; a tap then finds the cover drawn
// under it at that scroll. As the grid nears its end, the next of the library is asked for, from where
// it ends, and put after it.
func TestTheLibraryScrollsAndLoadsMore(t *testing.T) {
	noLibrary(t)
	var mu sync.Mutex
	var offsets []float64
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api" {
			http.NotFound(w, r) // the artists' pictures
			return
		}
		var body struct {
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		off, limit := body.Args["offset"].(float64), body.Args["limit"].(float64)
		mu.Lock()
		offsets = append(offsets, off)
		mu.Unlock()
		n := int(min(limit, max(150-off, 0))) // 150 artists in all
		out := libEntries("artist", n)
		for i := range out {
			out[i].Name = fmt.Sprintf("Artist %03d", int(off)+i)
		}
		w.Write(libJSON(out))
	}))
	defer srv.Close()
	libClient = func() (musicassistant.Client, bool) { return musicassistant.Client{URL: srv.URL, Token: "tok"}, true }

	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	d.openLibrary("media_player.ma_kitchen", "", false)
	count := func() int {
		l := d.libraryViewNow()
		if l == nil {
			return 0
		}
		if p := l.sheet.roots[libArtists]; len(p.sections) > 0 && !p.loading {
			return len(p.sections[0].entries)
		}
		return 0
	}
	waitUntil(t, "the first artists", func() bool { return count() == 48 })
	zones, _ := libDraw(r, d.libraryViewNow().sheet)
	content := libFind(t, zones, libPartContent, -1)
	at := image.Pt(content.r.Min.X+40, content.r.Min.Y+40)
	before, _, _ := r.libraryAt(at.X, at.Y)
	g := r.libGeometry()
	step := g.tileH + r.s(10)

	// One row of covers up.
	if !libDragBy(d, image.Pt(at.X, content.r.Max.Y-20), 0, -step) {
		t.Fatal("a drag up did not scroll")
	}
	if s := d.libraryViewNow().sheet.current().scroll; s != step {
		t.Errorf("scrolled %d, want %d", s, step)
	}
	libDraw(r, d.libraryViewNow().sheet)
	after, _, _ := r.libraryAt(at.X, at.Y)
	if before.kind != libPartItem || after.kind != libPartItem || after.index != before.index+g.cols {
		t.Errorf("under the finger: %+v before, %+v after a row's scroll", before, after)
	}
	libDragBy(d, at, 0, 5000) // back past the top
	if s := d.libraryViewNow().sheet.current().scroll; s != 0 {
		t.Errorf("scrolled %d above the top", s)
	}
	if libDragBy(d, at, 4, 4) {
		t.Error("a finger that wandered a little scrolled")
	}

	// To the end of what there is: the next is asked for as the next frame is put together.
	libDragBy(d, image.Pt(at.X, content.r.Max.Y-20), 0, -5000)
	libDraw(r, d.libraryViewNow().sheet)
	r.zmu.Lock()
	contentH, viewH, scrolled := r.libContentH, r.libViewH, r.libScrolled
	r.zmu.Unlock()
	if scrolled != contentH-viewH {
		t.Errorf("scrolled %d of %d in %d", scrolled, contentH, viewH)
	}
	d.libraryViewNow()
	waitUntil(t, "more artists", func() bool { return count() > 48 })
	mu.Lock()
	got := fmt.Sprint(offsets[:2])
	mu.Unlock()
	if got != "[0 48]" {
		t.Errorf("asked from %s, want [0 48]", got)
	}
	if e := d.libraryViewNow().sheet.roots[libArtists].sections[0].entries; e[48].Name != "Artist 048" {
		t.Errorf("the next part begins with %q", e[48].Name)
	}
}

// An artist's albums are a row that a finger drags along, apart from the page, and a tap finds the
// album drawn under it there.
func TestAnArtistsAlbumsScrollAlong(t *testing.T) {
	noLibrary(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	sheet := libSheetWith(libArtists, libEntries("artist", 4), "media_player.ma_kitchen")
	artist := newLibPage(libArtist, libEntries("artist", 1)[0])
	artist.loaded = true
	artist.sections = []libSection{{word: libAlbums, show: libShowRow, kind: "album", entries: libEntries("album", 12)},
		{word: libWordTopTracks, show: libShowTracks, kind: "track", entries: libEntries("track", 5)}}
	sheet.stack = []libPage{artist}
	setLibUp(d, &sheet)
	zones, _ := libDraw(r, sheet)
	row := libFind(t, zones, libPartRow, 0)
	at := image.Pt(row.r.Min.X+r.s(40), row.r.Min.Y+r.s(40))
	before, _, _ := r.libraryAt(at.X, at.Y)
	g := r.libGeometry()
	if !libDragBy(d, image.Pt(row.r.Max.X-r.s(40), at.Y), -(g.tile + g.gap), r.s(3)) {
		t.Fatal("a drag along the row did not scroll it")
	}
	p := d.libraryViewNow().sheet.current()
	if libAlong(p, 0) != g.tile+g.gap || p.scroll != 0 {
		t.Errorf("along %d, down %d, want %d along", libAlong(p, 0), p.scroll, g.tile+g.gap)
	}
	libDraw(r, d.libraryViewNow().sheet)
	after, _, _ := r.libraryAt(at.X, at.Y)
	if before.kind != libPartItem || after.index != before.index+1 {
		t.Errorf("under the finger: %+v before, %+v after an album's scroll", before, after)
	}
	libDragBy(d, at, -100000, 0)
	r.zmu.Lock()
	most := r.libRowMax[0]
	r.zmu.Unlock()
	if p := d.libraryViewNow().sheet.current(); libAlong(p, 0) != most || most <= 0 {
		t.Errorf("along %d past its end %d", libAlong(p, 0), most)
	}
}

// An empty tab says so and offers the search, which a tap goes to.
func TestAnEmptyTabOffersTheSearch(t *testing.T) {
	noLibrary(t)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	d := &Display{r: r, poke: make(chan struct{}, 1)}
	for _, tab := range []int{libRadio, libPlaylists} {
		sheet := libSheetWith(tab, nil, "media_player.ma_kitchen")
		setLibUp(d, &sheet)
		zones, _ := libDraw(r, sheet)
		d.libraryTap(libMiddle(libFind(t, zones, libPartGoSearch, -1)))
		if l := d.libraryViewNow().sheet; l.tab != libSearch {
			t.Errorf("tab %d: the search button went to tab %d", tab, l.tab)
		}
	}
}

// A library of saved tracks alone: its Artists and Albums tabs are the tracks' artists and albums, each
// once and by name, an album without a picture taking its track's, and only those with an id to open.
func TestArtistsAndAlbumsFromSavedTracks(t *testing.T) {
	track := func(name, album, albumID string, artists ...string) musicassistant.Entry {
		e := musicassistant.Entry{Name: name, URI: "spotify://track/" + name, MediaType: "track",
			Image: &musicassistant.Image{Type: "thumb", ProxyID: "cover-" + albumID}}
		if album != "" {
			e.Album = &musicassistant.Entry{Name: album, ItemID: albumID, Provider: "spotify--a", URI: "spotify://album/" + albumID}
		}
		for _, a := range artists {
			e.Artists = append(e.Artists, musicassistant.Entry{Name: a, ItemID: "id-" + a, Provider: "spotify--a", URI: "spotify://artist/" + a})
		}
		return e
	}
	tracks := []musicassistant.Entry{
		track("One", "Zephyr", "z1", "Moss", "Alder"),
		track("Two", "Zephyr", "z1", "Moss"),
		track("Three", "aurora", "a1", "Birch"),
		track("Four", "", "", "Birch"),
		{Name: "Five", Album: &musicassistant.Entry{Name: "Named only"}},
	}
	artists, albums := libArtistsAndAlbums(tracks)
	names := func(list []musicassistant.Entry) string {
		var n []string
		for _, e := range list {
			n = append(n, e.Name+":"+e.MediaType)
		}
		return strings.Join(n, ",")
	}
	if got := names(artists); got != "Alder:artist,Birch:artist,Moss:artist" {
		t.Errorf("artists %s", got)
	}
	if got := names(albums); got != "aurora:album,Zephyr:album" {
		t.Errorf("albums %s", got)
	}
	if a := albums[1]; a.Provider != "spotify--a" || a.ItemID != "z1" || a.Image == nil || a.Image.ProxyID != "cover-z1" || a.By() != "Moss, Alder" {
		t.Errorf("an album from its tracks: %+v", a)
	}

	// The tab: the library's own list is empty, so the tracks are read and the tab made of them, once
	// for both tabs.
	var mu sync.Mutex
	var asked []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Command string         `json:"command"`
			Args    map[string]any `json:"args"`
		}
		json.NewDecoder(r.Body).Decode(&body)
		mu.Lock()
		asked = append(asked, body.Command)
		mu.Unlock()
		if body.Command == "music/tracks/library_items" && body.Args["offset"].(float64) == 0 {
			w.Write(libJSON(tracks))
			return
		}
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()
	libDerived.Lock()
	libDerived.server = ""
	libDerived.Unlock()
	c := musicassistant.Client{URL: srv.URL, Token: "tok"}
	sections, more, err := fetchLibPage(context.Background(), c, newLibPage(libAlbums, musicassistant.Entry{}), 48)
	if err != nil || more || len(sections) != 1 || !sections[0].derived || names(sections[0].entries) != "aurora:album,Zephyr:album" {
		t.Errorf("the Albums tab from tracks: %+v %v %v", sections, more, err)
	}
	if _, _, err := fetchLibPage(context.Background(), c, newLibPage(libArtists, musicassistant.Entry{}), 48); err != nil {
		t.Error(err)
	}
	mu.Lock()
	got := strings.Join(asked, ",")
	mu.Unlock()
	if got != "music/albums/library_items,music/tracks/library_items,music/artists/library_items" {
		t.Errorf("asked %s", got)
	}
}

// libJSON is entries as the server sends them.
func libJSON(tracks []musicassistant.Entry) []byte {
	var out []map[string]any
	named := func(e musicassistant.Entry) map[string]any {
		return map[string]any{"name": e.Name, "item_id": e.ItemID, "provider": e.Provider, "uri": e.URI}
	}
	for _, t := range tracks {
		m := map[string]any{"name": t.Name, "uri": t.URI, "media_type": t.MediaType, "item_id": t.ItemID, "provider": t.Provider}
		if t.Image != nil {
			m["image"] = map[string]any{"type": t.Image.Type, "proxy_id": t.Image.ProxyID, "path": "/x.jpg"}
		}
		if t.Album != nil {
			m["album"] = named(*t.Album)
		}
		var artists []any
		for _, a := range t.Artists {
			artists = append(artists, named(a))
		}
		m["artists"] = artists
		out = append(out, m)
	}
	b, _ := json.Marshal(out)
	return b
}

// A card whose tap navigates to the library's hash opens the library instead of a view, to play on
// Music Assistant's player for the card's media player, found off the finger's goroutine; a card
// without a player plays on this device's.
func TestALibraryCardOpensTheLibrary(t *testing.T) {
	noLibrary(t)
	found := make(chan string, 2)
	libFindPlayer = func(entity string) string {
		found <- entity
		if entity == "media_player.sonos_kitchen" {
			return "media_player.ma_kitchen"
		}
		return ""
	}
	page := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{{Tiles: []dashboard.Tile{
		{Name: "Library", Icon: "bookshelf", Tap: &dashboard.Action{View: dashboard.LibraryPath, Entity: "media_player.sonos_kitchen"}},
		{Name: "Here", Icon: "bookshelf", Tap: &dashboard.Action{View: dashboard.LibraryPath}},
	}}}}}}
	for i, want := range []struct{ entity, target string }{{"media_player.sonos_kitchen", "media_player.ma_kitchen"}, {"", ""}} {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page})
		d := &Display{r: r, poke: make(chan struct{}, 1)}
		tiles, _ := r.dash()
		if len(tiles) != 2 {
			t.Fatalf("%d tiles drawn", len(tiles))
		}
		d.drawnTap((tiles[i].r.Min.X+tiles[i].r.Max.X)/2, (tiles[i].r.Min.Y+tiles[i].r.Max.Y)/2)
		if d.libraryViewNow() == nil {
			t.Fatalf("card %d did not open the library", i)
		}
		select {
		case e := <-found:
			if e != want.entity {
				t.Errorf("card %d looked for the player of %q, want %q", i, e, want.entity)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("card %d looked for no player", i)
		}
		waitUntil(t, "the player", func() bool { return !d.libraryViewNow().sheet.finding })
		if l := d.libraryViewNow().sheet; l.target != want.target || l.from != want.entity {
			t.Errorf("card %d plays on %q from %q, want %q", i, l.target, l.from, want.target)
		}
	}
}

// The media sheet offers the library beside Done only where Music Assistant plays to its player, and
// a tap on it puts the library up in the sheet's place, to play on that player, to come back to.
func TestTheMediaSheetsLibraryButton(t *testing.T) {
	noLibrary(t)
	now := dashboard.MediaNow{Entity: "media_player.sonos_kitchen", Name: "Kitchen", State: "idle", Volume: 0.3}
	for _, c := range []struct {
		name  string
		lists dashboard.MediaLists
		shown bool
	}{
		{"music assistant", dashboard.MediaLists{MusicAssistant: true, Target: "media_player.ma_kitchen"}, true},
		{"not to this player", dashboard.MediaLists{MusicAssistant: true}, false},
		{"none", dashboard.MediaLists{}, false},
	} {
		r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
		sheet := mediaSheet{entity: now.Entity, lists: c.lists, volume: -1}
		v := mediaView{sheet: sheet, now: now}
		r.draw(scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: fourControls(), dashMedia: &v})
		r.zmu.Lock()
		zones, card := r.mediaZones, r.mediaCard
		r.zmu.Unlock()
		var lib *mediaZone
		for i := range zones {
			if zones[i].kind == mediaPartLibrary {
				lib = &zones[i]
			}
		}
		if (lib != nil) != c.shown {
			t.Errorf("%s: Library shown %v", c.name, lib != nil)
		}
		if lib == nil {
			continue
		}
		if !lib.r.In(card) {
			t.Errorf("%s: Library at %v off the sheet %v", c.name, lib.r, card)
		}
		d := &Display{r: r, poke: make(chan struct{}, 1)}
		d.dashMedia = &sheet
		d.mediaTap(libMiddle(*lib))
		l := d.libraryViewNow()
		if l == nil || l.sheet.target != "media_player.ma_kitchen" || l.sheet.from != now.Entity || l.sheet.finding || d.dashMedia != nil {
			t.Errorf("%s: Library opened %+v, the media sheet left %v", c.name, l, d.dashMedia != nil)
		}
	}
}

// A picture the proxy will not make at the size asked for (400) is asked for once more as it is, and
// comes back square at the size it is drawn, with its corners clear, or round for an artist.
func TestALibraryPictureFallsBackToItsOriginal(t *testing.T) {
	var asked []string
	swapLibFetch(t, func(_ context.Context, u string) ([]byte, int, error) {
		asked = append(asked, u)
		if strings.Contains(u, "size=") {
			return nil, http.StatusBadRequest, nil
		}
		img := image.NewRGBA(image.Rect(0, 0, 300, 200))
		for i := range img.Pix {
			img.Pix[i] = 200
			if i%4 == 3 {
				img.Pix[i] = 255
			}
		}
		var b bytes.Buffer
		png.Encode(&b, img)
		return b.Bytes(), http.StatusOK, nil
	})
	img, err := loadLibPicture("http://ma.invalid:8095/imageproxy/abc?size=256", 100, false)
	if err != nil {
		t.Fatal(err)
	}
	if fmt.Sprint(asked) != "[http://ma.invalid:8095/imageproxy/abc?size=256 http://ma.invalid:8095/imageproxy/abc]" {
		t.Errorf("asked %v", asked)
	}
	if img.Rect.Dx() != 100 || img.Rect.Dy() != 100 || img.RGBAAt(0, 0).A != 0 || img.RGBAAt(50, 50).A != 255 || img.RGBAAt(8, 8).A != 255 {
		t.Errorf("a picture of %v, corner %v, middle %v", img.Rect, img.RGBAAt(0, 0), img.RGBAAt(50, 50))
	}
	round, err := loadLibPicture("http://ma.invalid:8095/imageproxy/abc", 100, true)
	if err != nil || round.RGBAAt(8, 8).A != 0 || round.RGBAAt(1, 50).A < 200 || round.RGBAAt(50, 50).A != 255 {
		t.Errorf("a round picture: %v, inside corner %v, edge %v", err, round.RGBAAt(8, 8), round.RGBAAt(1, 50))
	}
	if _, ok := withoutSize("http://ma.invalid/imageproxy/abc"); ok {
		t.Error("a picture without a size has one to drop")
	}
}

// The library keeps as many pictures as it may, the ones drawn last, and lets the oldest go.
func TestTheLibrarysPicturesAreBounded(t *testing.T) {
	swapLibFetch(t, func(_ context.Context, u string) ([]byte, int, error) {
		var b bytes.Buffer
		png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 8, 8)))
		return b.Bytes(), http.StatusOK, nil
	})
	p := &libPictures{}
	for i := 0; i < libPicsMost+20; i++ {
		p.picture(fmt.Sprintf("http://ma.invalid/imageproxy/%d", i), 8, false)
		for end := time.Now().Add(2 * time.Second); time.Now().Before(end); time.Sleep(time.Millisecond) {
			p.mu.Lock()
			waiting := len(p.asked)
			p.mu.Unlock()
			if waiting == 0 {
				break
			}
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.order.Len() != libPicsMost || len(p.kept) != libPicsMost {
		t.Errorf("%d pictures kept, want %d", p.order.Len(), libPicsMost)
	}
	if _, ok := p.kept[libPicKey("http://ma.invalid/imageproxy/0", 8, false)]; ok {
		t.Error("the oldest picture is still kept")
	}
}

// A track's length is written as a music app writes it.
func TestLibDuration(t *testing.T) {
	for in, want := range map[int]string{0: "", 7: "0:07", 187: "3:07", 3765: "1:02:45"} {
		if got := libDuration(in); got != want {
			t.Errorf("%d seconds: %q, want %q", in, got, want)
		}
	}
}

// A track tapped in a list of tracks queues the tracks after it, up to libPlayListMax in all; other
// lists, and anything but replacing the queue, play or queue the one item alone.
func TestATrackTapQueuesTheRestOfItsList(t *testing.T) {
	tracks := libEntries("track", 150)
	list := libSection{word: -1, show: libShowTracks, kind: "track", entries: tracks}
	if got := libTracksAfter(list, 149); len(got) != 0 {
		t.Errorf("the last track has %d after it", len(got))
	}
	if got := libTracksAfter(list, 2); len(got) != libPlayListMax-1 || got[0].URI != tracks[3].URI || got[len(got)-1].URI != tracks[libPlayListMax+1].URI {
		t.Errorf("tracks after the third: %d, want %d from %s", len(got), libPlayListMax-1, tracks[3].URI)
	}
	list.entries = []musicassistant.Entry{tracks[0], {Name: "no URI"}, {URI: "library://album/1", MediaType: "album"}, tracks[1]}
	if got := libTracksAfter(list, 0); len(got) != 1 || got[0].URI != tracks[1].URI {
		t.Errorf("tracks after the first, skipping the ones that are not playable tracks: %+v", got)
	}
	for _, s := range []libSection{
		{show: libShowGrid, kind: "track", entries: tracks},
		{show: libShowTracks, kind: "", entries: tracks}, // mixed results, as in Recent or Browse
		{show: libShowTracks, kind: "chapter", entries: tracks},
	} {
		if got := libTracksAfter(s, 0); got != nil {
			t.Errorf("show %d kind %q queued %d tracks after the first", s.show, s.kind, len(got))
		}
	}

	// A list page plays on; a search hit and a favorite song play alone (#694).
	for what, want := range map[int]int{libAlbum: 2, libPlaylist: 2, libSearch: 0, libFavorites: 0} {
		p := &libPage{what: what, sections: []libSection{{word: -1, show: libShowTracks, kind: "track", entries: tracks[:3]}}}
		if got := libTapPlaysOn(p, 0, 0); len(got) != want {
			t.Errorf("page %d: a tap on the first track queued %d after it, want %d", what, len(got), want)
		}
	}

	var mu sync.Mutex
	var plays []map[string]any
	noLibrary(t)
	prev := sheetTap
	sheetTap = func(a dashboard.Action) {
		mu.Lock()
		defer mu.Unlock()
		if a.Service == "music_assistant.play_media" {
			plays = append(plays, a.Data)
		}
	}
	t.Cleanup(func() { sheetTap = prev })
	d := &Display{poke: make(chan struct{}, 1)}
	d.libPlay("media_player.ma_kitchen", tracks[0], "track", false, libEnqueueNext, tracks[1])
	mu.Lock()
	defer mu.Unlock()
	if len(plays) != 1 || plays[0]["media_id"] != tracks[0].URI {
		t.Errorf("Play next with a list asked %v, want the track alone", plays)
	}
}
