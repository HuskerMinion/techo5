package home

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestParseSlideshowExcludes(t *testing.T) {
	got := ParseSlideshowExcludes("\n /Private/ , 2020//Raw/ ,\r\n  private  ,\n , / , */Temp* \n")
	want := []string{"Private", "2020/Raw", "*/Temp*"}
	if !slices.Equal(got, want) {
		t.Fatalf("ParseSlideshowExcludes = %q, want %q", got, want)
	}
	if empty := ParseSlideshowExcludes(" , \n / "); len(empty) != 0 {
		t.Errorf("empty input gave %q, want empty", empty)
	}
	if s := FormatSlideshowExcludes(want); s != "Private, 2020/Raw, */Temp*" {
		t.Errorf("FormatSlideshowExcludes = %q", s)
	}
}

func TestMatchSlideshowExclude(t *testing.T) {
	patterns := []string{
		"Private",
		"2020/Receipts",
		"*/Raw",
		"2021/*_tmp*",
		"[2022]",
		"a*b*c",
	}
	cases := []struct {
		rel  string
		want bool
	}{
		{"Private", true},
		{"PRIVATE", true},
		{"private/2020/beach", true},
		{"/Private/sub/", true},
		{"2020/Private", false}, // relative to source, not anywhere in tree
		{"2020/Receipts", true},
		{"2020/receipts/tax", true},
		{"2021/Receipts", false},
		{"Receipts", false},
		{"2020/Raw", true},
		{"2020/raw/dng", true},
		{"Raw", false},
		{"2020/2021/Raw", false}, // '*' stays within one path segment
		{"2021/trip_TMP_1", true},
		{"2021/trip_tmp/sub", true},
		{"2021/trip_jpg", false},
		{"[2022]", true},
		{"[2022]/sub", true},
		{"2", false}, // brackets are literal, not a character class
		{"axxxbyyyc", true},
		{"abc", true},
		{"ab", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := MatchSlideshowExclude(tc.rel, patterns); got != tc.want {
			t.Errorf("MatchSlideshowExclude(%q) = %v, want %v", tc.rel, got, tc.want)
		}
	}
}

func TestSlideshowFolderName(t *testing.T) {
	cases := []struct {
		id   string
		want string
	}{
		{"", "None chosen"},
		{LocalPhotos, "On this device"},
		{"media-source://media_source", "All photos"},
		{"media-source://media_source/", "All photos"},
		{"media-source://media_source/.", "All photos"},
		{"media-source://media_source/photos/.", "photos"},
		{"media-source://media_source/photos/./", "photos"},
		{"media-source://media_source/local/Family%20Trips/.", "Family Trips"},
		{"media-source://media_source/local/Family%20Trips/2024", "2024"},
		{"media-source://synology_dsm/Album/.", "Album"},
	}
	for _, tc := range cases {
		if got := slideshowFolderName(tc.id); got != tc.want {
			t.Errorf("slideshowFolderName(%q) = %q, want %q", tc.id, got, tc.want)
		}
	}
}

// fakeBrowseTreeHA serves a media_source tree over Home Assistant's websocket API and records every
// folder id requested so tests can assert excluded and system folders are never listed.
func fakeBrowseTreeHA(t *testing.T, tree map[string]hass.Media) func() []string {
	t.Helper()
	var mu sync.Mutex
	var requested []string
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
			http.NotFound(w, r)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "auth_required", "ha_version": "2026.9.0"})
		var auth map[string]string
		if err := c.ReadJSON(&auth); err != nil {
			return
		}
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var cmd map[string]any
			if err := c.ReadJSON(&cmd); err != nil {
				return
			}
			id, _ := cmd["media_content_id"].(string)
			mu.Lock()
			requested = append(requested, id)
			mu.Unlock()
			m, ok := tree[id]
			if !ok {
				_ = c.WriteJSON(map[string]any{
					"id": cmd["id"], "type": "result", "success": false,
					"error": map[string]string{"code": "browse_media_failed", "message": "not found"},
				})
				continue
			}
			_ = c.WriteJSON(map[string]any{
				"id": cmd["id"], "type": "result", "success": true, "result": m,
			})
		}
	}))
	t.Cleanup(srv.Close)

	oldPath := hass.Path
	hass.Path = filepath.Join(t.TempDir(), "hass.json")
	t.Cleanup(func() { hass.Path = oldPath })
	if err := hass.Get().Set(srv.URL, "test-token"); err != nil {
		t.Fatal(err)
	}
	return func() []string {
		mu.Lock()
		defer mu.Unlock()
		return slices.Clone(requested)
	}
}

func testPhoto(id string) hass.Media {
	return hass.Media{Title: id, ID: id, Kind: "image/jpeg", CanPlay: true}
}

func testFolder(title, id string) hass.Media {
	return hass.Media{Title: title, ID: id, CanExpand: true}
}

func TestGatherSkipsExcludedAndSystemFolders(t *testing.T) {
	root := "media-source://media_source/photos/."
	tree := map[string]hass.Media{
		root: {
			Title: "photos", ID: root, CanExpand: true,
			Children: []hass.Media{
				testPhoto("root.jpg"),
				testFolder("2024", "media-source://media_source/photos/2024"),
				testFolder("Private", "media-source://media_source/photos/Private"),
				testFolder("@eaDir", "media-source://media_source/photos/@eaDir"),
				testFolder("2023", "media-source://media_source/photos/2023"),
			},
		},
		"media-source://media_source/photos/2024": {
			Title: "2024", ID: "media-source://media_source/photos/2024", CanExpand: true,
			Children: []hass.Media{
				testPhoto("2024.jpg"),
				testFolder("Trip", "media-source://media_source/photos/2024/Trip"),
				testFolder("raw_edits", "media-source://media_source/photos/2024/raw_edits"),
			},
		},
		"media-source://media_source/photos/2024/Trip": {
			Title: "Trip", ID: "media-source://media_source/photos/2024/Trip", CanExpand: true,
			Children: []hass.Media{testPhoto("trip.jpg")},
		},
		"media-source://media_source/photos/2024/raw_edits": {
			Title: "raw_edits", ID: "media-source://media_source/photos/2024/raw_edits", CanExpand: true,
			Children: []hass.Media{testPhoto("raw.jpg")},
		},
		"media-source://media_source/photos/Private": {
			Title: "Private", ID: "media-source://media_source/photos/Private", CanExpand: true,
			Children: []hass.Media{
				testPhoto("priv.jpg"),
				testFolder("Deep", "media-source://media_source/photos/Private/Deep"),
			},
		},
		"media-source://media_source/photos/Private/Deep": {
			Title: "Deep", ID: "media-source://media_source/photos/Private/Deep", CanExpand: true,
			Children: []hass.Media{testPhoto("deep.jpg")},
		},
		"media-source://media_source/photos/@eaDir": {
			Title: "@eaDir", ID: "media-source://media_source/photos/@eaDir", CanExpand: true,
			Children: []hass.Media{testPhoto("thumb.jpg")},
		},
		"media-source://media_source/photos/2023": {
			Title: "2023", ID: "media-source://media_source/photos/2023", CanExpand: true,
			Children: []hass.Media{testPhoto("2023.jpg")},
		},
	}

	requested := fakeBrowseTreeHA(t, tree)
	photos, scan, err := gatherSlideshowScan(config.Slideshow{
		Source:  root,
		Exclude: []string{"private", "*/*_edits"},
	})
	if err != nil {
		t.Fatal(err)
	}
	var gotIDs []string
	for _, p := range photos {
		gotIDs = append(gotIDs, p.ID)
	}
	wantIDs := []string{"root.jpg", "2024.jpg", "2023.jpg", "trip.jpg"}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Errorf("gathered %q, want %q", gotIDs, wantIDs)
	}
	gotReq := requested()
	for _, forbidden := range []string{
		"media-source://media_source/photos/Private",
		"media-source://media_source/photos/Private/Deep",
		"media-source://media_source/photos/@eaDir",
		"media-source://media_source/photos/2024/raw_edits",
	} {
		if slices.Contains(gotReq, forbidden) {
			t.Errorf("walk descended into skipped folder %q (requested=%q)", forbidden, gotReq)
		}
	}
	if scan.Photos != 4 || scan.Folders != 4 || scan.LeftOut != 3 || scan.At.IsZero() {
		t.Errorf("scan = %+v, want Photos=4 Folders=4 LeftOut=3 non-zero At", scan)
	}
}

func TestGatherReservoirSamplesWholeLibrary(t *testing.T) {
	oldCap := slideshowPhotoCap
	slideshowPhotoCap = 60
	t.Cleanup(func() { slideshowPhotoCap = oldCap })

	root := "media-source://media_source/photos/."
	tree := map[string]hass.Media{}
	var rootChildren []hass.Media
	const folderCount = 10
	const perFolder = 30
	for fi := 0; fi < folderCount; fi++ {
		fid := fmt.Sprintf("media-source://media_source/photos/f%02d", fi)
		rootChildren = append(rootChildren, testFolder(fmt.Sprintf("f%02d", fi), fid))
		var kids []hass.Media
		for pi := 0; pi < perFolder; pi++ {
			seq := fi*perFolder + pi
			kids = append(kids, testPhoto(fmt.Sprintf("f%02d/%04d.jpg", fi, seq)))
		}
		tree[fid] = hass.Media{Title: fmt.Sprintf("f%02d", fi), ID: fid, CanExpand: true, Children: kids}
	}
	tree[root] = hass.Media{Title: "photos", ID: root, CanExpand: true, Children: rootChildren}

	fakeBrowseTreeHA(t, tree)
	photos, scan, err := gatherSlideshowScan(config.Slideshow{
		Source:  root,
		InOrder: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 60 {
		t.Fatalf("len(photos) = %d, want cap 60", len(photos))
	}
	if scan.Photos != folderCount*perFolder || scan.Folders != folderCount+1 {
		t.Errorf("scan = %+v, want Photos=%d Folders=%d", scan, folderCount*perFolder, folderCount+1)
	}

	// Verify photos from the last folders (f07..f09, well past the first 60 photos) are represented,
	// and that InOrder keeps the sampled set in encounter order.
	fromLast := 0
	prevSeq := -1
	for _, p := range photos {
		if strings.HasPrefix(p.ID, "f07/") || strings.HasPrefix(p.ID, "f08/") || strings.HasPrefix(p.ID, "f09/") {
			fromLast++
		}
		parts := strings.Split(strings.TrimSuffix(p.ID, ".jpg"), "/")
		seq, err := strconv.Atoi(parts[1])
		if err != nil {
			t.Fatalf("parse seq from %q: %v", p.ID, err)
		}
		if seq <= prevSeq {
			t.Errorf("InOrder not preserved: %d came after %d", seq, prevSeq)
		}
		prevSeq = seq
	}
	if fromLast == 0 {
		t.Error("no photos from the last folders (f07..f09) were included in the sample")
	}
}

func TestSlideshowEntitiesAndExcludeRescan(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	f.Restore(config.Get())

	ents := esphome.NewEntities()
	if err := ents.Add(f.Entities()...); err != nil {
		t.Fatalf("Entities() registration failed: %v", err)
	}
	var ids []string
	for _, e := range f.Entities() {
		switch ent := e.(type) {
		case *esphome.Text:
			ids = append(ids, ent.ObjectID)
		case *esphome.TextSensor:
			ids = append(ids, ent.ObjectID)
		}
	}
	for _, id := range []string{"slideshow_source", "slideshow_exclude", "slideshow_scan"} {
		if got := slices.Contains(ids, id); got != hasScreen {
			t.Errorf("entity %q present=%v, want %v (hasScreen=%v)", id, got, hasScreen, hasScreen)
		}
	}

	if f.slideshowSourceTxt.MaxLength != slideshowTextMax || f.slideshowExcludeTxt.MaxLength != slideshowTextMax {
		t.Errorf("text MaxLength = (%d, %d), want %d", f.slideshowSourceTxt.MaxLength, f.slideshowExcludeTxt.MaxLength, slideshowTextMax)
	}

	genOf := func() uint64 {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.slideshowGen
	}

	// Setting slideshow_source updates config and triggers a rescan.
	gen0 := genOf()
	f.slideshowSourceTxt.OnCommand("  media-source://media_source/photos/.  ")
	if got := config.Get().Home.Slideshow.Source; got != "media-source://media_source/photos/." {
		t.Fatalf("source = %q, want trimmed media_dirs id", got)
	}
	if genOf() == gen0 {
		t.Error("changing slideshow_source did not bump slideshowGen")
	}

	// Setting slideshow_exclude saves the cleaned list and rescans right away.
	gen1 := genOf()
	f.slideshowExcludeTxt.OnCommand("Private, /2020/Raw/ , private")
	wantEx := []string{"Private", "2020/Raw"}
	if got := config.Get().Home.Slideshow.Exclude; !slices.Equal(got, wantEx) {
		t.Fatalf("exclude = %q, want %q", got, wantEx)
	}
	if genOf() == gen1 {
		t.Error("changing slideshow_exclude did not bump slideshowGen")
	}

	// Scan summary formatting.
	at := time.Date(2026, 6, 1, 14, 5, 0, 0, time.Local)
	if got := formatSlideshowScan(SlideshowScan{}); got != "Not scanned yet" {
		t.Errorf("empty scan = %q", got)
	}
	if got := formatSlideshowScan(SlideshowScan{Photos: 8412, Folders: 212, LeftOut: 3, At: at}); got != "8,412 photos in 212 folders, 3 folders left out, scanned 14:05" {
		t.Errorf("full scan = %q", got)
	}
	if got := formatSlideshowScan(SlideshowScan{Photos: 1, Folders: 1, LeftOut: 1, At: at}); got != "1 photo in 1 folder, 1 folder left out, scanned 14:05" {
		t.Errorf("singular scan = %q", got)
	}
	if got := formatSlideshowScan(SlideshowScan{Photos: 50, Folders: 2, LeftOut: 0, At: at}); got != "50 photos in 2 folders, scanned 14:05" {
		t.Errorf("no-leftout scan = %q", got)
	}
}

// A browse whose websocket drops halfway through must fail the gather rather than recording and
// caching the partial photo count for an hour, so the next look retries and finds the full tree (#940).
func TestDroppedWalkIsNotCachedAsFinalScan(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	root := "media-source://media_source/photos/."
	tree := map[string]hass.Media{
		root: {
			Title: "photos", ID: root, CanExpand: true,
			Children: []hass.Media{
				testPhoto("root.jpg"),
				testFolder("f01", "media-source://media_source/photos/f01"),
				testFolder("f02", "media-source://media_source/photos/f02"),
				testFolder("f03", "media-source://media_source/photos/f03"),
			},
		},
		"media-source://media_source/photos/f01": {
			Title: "f01", ID: "media-source://media_source/photos/f01", CanExpand: true,
			Children: []hass.Media{testPhoto("f01.jpg")},
		},
		"media-source://media_source/photos/f02": {
			Title: "f02", ID: "media-source://media_source/photos/f02", CanExpand: true,
			Children: []hass.Media{testPhoto("f02.jpg")},
		},
		"media-source://media_source/photos/f03": {
			Title: "f03", ID: "media-source://media_source/photos/f03", CanExpand: true,
			Children: []hass.Media{testPhoto("f03.jpg")},
		},
	}

	var mu sync.Mutex
	conns := 0
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/websocket" {
			http.NotFound(w, r)
			return
		}
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer c.Close()
		mu.Lock()
		conns++
		attempt := conns
		mu.Unlock()
		_ = c.WriteJSON(map[string]string{"type": "auth_required", "ha_version": "2026.9.0"})
		var auth map[string]string
		if err := c.ReadJSON(&auth); err != nil {
			return
		}
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var cmd map[string]any
			if err := c.ReadJSON(&cmd); err != nil {
				return
			}
			id, _ := cmd["media_content_id"].(string)
			if attempt == 1 && id == "media-source://media_source/photos/f02" {
				// First scan drops halfway through; the retry completes the full tree.
				return
			}
			m := tree[id]
			_ = c.WriteJSON(map[string]any{
				"id": cmd["id"], "type": "result", "success": true, "result": m,
			})
		}
	}))
	t.Cleanup(srv.Close)

	oldPath := hass.Path
	hass.Path = filepath.Join(t.TempDir(), "hass.json")
	t.Cleanup(func() { hass.Path = oldPath })
	if err := hass.Get().Set(srv.URL, "test-token"); err != nil {
		t.Fatal(err)
	}

	h := config.Slideshow{Source: root}
	if err := config.Set().Home().Slideshow(h); err != nil {
		t.Fatal(err)
	}

	f := &Feature{}
	if !f.ensureSlideshowGathered(h) {
		t.Fatal("first gather with a mid-walk drop showed nothing; the photos read so far should be kept")
	}
	if scan := f.SlideshowScan(); scan.Failed != 1 || scan.Photos != 2 {
		t.Fatalf("partial scan = %+v, want Failed=1 Photos=2", scan)
	}
	f.mu.Lock()
	left := f.slideshow.browsed.Add(browseEvery).Sub(time.Now())
	f.mu.Unlock()
	if left <= 0 || left > partialRetry {
		t.Fatalf("partial scan kept for %v more, want a retry within %v", left, partialRetry)
	}
	if !f.ensureSlideshowGathered(h) {
		t.Fatal("partial list dropped before its retry")
	}
	if scan := f.SlideshowScan(); scan.Photos != 2 {
		t.Fatalf("re-walked before partialRetry: scan = %+v", scan)
	}

	// The retry is due once partialRetry is over.
	f.mu.Lock()
	f.slideshow.browsed = f.slideshow.browsed.Add(-partialRetry - time.Second)
	f.mu.Unlock()
	if !f.ensureSlideshowGathered(h) {
		t.Fatal("second gather did not recover after mid-walk drop")
	}
	if scan := f.SlideshowScan(); scan.Photos != 4 || scan.Folders != 4 || scan.Failed != 0 {
		t.Errorf("scan = %+v, want Photos=4 Folders=4 Failed=0", scan)
	}
}

// Partial gathers in a row wait longer each time, so a library that cannot be walked in time is not
// walked again every two minutes all day (#940).
func TestPartialWaitBacksOff(t *testing.T) {
	want := []time.Duration{2 * time.Minute, 4 * time.Minute, 8 * time.Minute, 16 * time.Minute, 32 * time.Minute, browseEvery, browseEvery}
	for n, w := range want {
		if got := partialWait(n); got != w {
			t.Errorf("partialWait(%d) = %v, want %v", n, got, w)
		}
	}
}

// A walk that breaks off before any photo is read (a root of year folders, the first one timing out)
// is a source that could not be read, not an empty one.
func TestWalkBrokenBeforeAnyPhotoIsUnreadable(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	root := "media-source://media_source/photos/."
	up := websocket.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := up.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		_ = c.WriteJSON(map[string]string{"type": "auth_required", "ha_version": "2026.9.0"})
		var auth map[string]string
		if c.ReadJSON(&auth) != nil {
			return
		}
		_ = c.WriteJSON(map[string]string{"type": "auth_ok"})
		for {
			var cmd map[string]any
			if c.ReadJSON(&cmd) != nil {
				return
			}
			if cmd["media_content_id"] != root {
				return // the first year folder drops the connection
			}
			_ = c.WriteJSON(map[string]any{"id": cmd["id"], "type": "result", "success": true, "result": hass.Media{
				Title: "photos", ID: root, CanExpand: true,
				Children: []hass.Media{testFolder("2024", "media-source://media_source/photos/2024")},
			}})
		}
	}))
	t.Cleanup(srv.Close)
	oldPath := hass.Path
	hass.Path = filepath.Join(t.TempDir(), "hass.json")
	t.Cleanup(func() { hass.Path = oldPath })
	if err := hass.Get().Set(srv.URL, "test-token"); err != nil {
		t.Fatal(err)
	}
	h := config.Slideshow{Source: root}
	if _, _, err := gatherSlideshowFull(h); err == nil {
		t.Fatal("a walk broken off before any photo came back as a readable, empty source")
	}
}
