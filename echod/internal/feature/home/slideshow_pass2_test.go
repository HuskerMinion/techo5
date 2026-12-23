package home

import (
	"context"
	"errors"
	"fmt"
	"image"
	"image/color"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

func TestParsePhotoDateFromNamesAndFolders(t *testing.T) {
	cases := []struct {
		title string
		id    string
		want  photoDate
	}{
		// Filename formats.
		{"IMG_20180512_123456.jpg", "media-source://media_source/photos/IMG_20180512_123456.jpg", photoDate{2018, 5, 12}},
		{"PXL_20210704_182200123.jpg", "media-source://media_source/photos/PXL_20210704_182200123.jpg", photoDate{2021, 7, 4}},
		{"2018-05-12 Beach.jpg", "media-source://media_source/photos/2018-05-12%20Beach.jpg", photoDate{2018, 5, 12}},
		{"20180512_sunset.png", "media-source://media_source/photos/20180512_sunset.png", photoDate{2018, 5, 12}},
		{"2018_05_12.jpeg", "media-source://media_source/photos/2018_05_12.jpeg", photoDate{2018, 5, 12}},
		{"2018.05.12 vacation.jpg", "media-source://media_source/photos/2018.05.12%20vacation.jpg", photoDate{2018, 5, 12}},
		{"20190815143022.jpg", "media-source://media_source/photos/20190815143022.jpg", photoDate{2019, 8, 15}},
		{"VID-20200229-WA0001.jpg", "media-source://media_source/photos/VID-20200229-WA0001.jpg", photoDate{2020, 2, 29}},

		// Folder path formats when the filename has no date.
		{"DSC0001.JPG", "media-source://media_source/photos/2018/05/12/DSC0001.JPG", photoDate{2018, 5, 12}},
		{"DSC0002.JPG", "media-source://media_source/photos/2018-05-12%20Trip/DSC0002.JPG", photoDate{2018, 5, 12}},
		{"DSC0003.JPG", "media-source://media_source/photos/2018/05/DSC0003.JPG", photoDate{2018, 5, 0}},
		{"DSC0004.JPG", "media-source://media_source/photos/2018-05%20Spring/DSC0004.JPG", photoDate{2018, 5, 0}},

		// Filename date wins over folder date.
		{"IMG_20190601_090000.jpg", "media-source://media_source/photos/2018/05/12/IMG_20190601_090000.jpg", photoDate{2019, 6, 1}},

		// Bad and impossible dates must be rejected.
		{"IMG_20180230_120000.jpg", "media-source://media_source/photos/IMG_20180230_120000.jpg", photoDate{}},
		{"IMG_20190229_120000.jpg", "media-source://media_source/photos/IMG_20190229_120000.jpg", photoDate{}}, // 2019 not leap year
		{"IMG_20181301_120000.jpg", "media-source://media_source/photos/IMG_20181301_120000.jpg", photoDate{}},
		{"2018-05-32.jpg", "media-source://media_source/photos/2018-05-32.jpg", photoDate{}},
		{"1234567890.jpg", "media-source://media_source/photos/1234567890.jpg", photoDate{}},
		{"1850-01-01.jpg", "media-source://media_source/photos/1850-01-01.jpg", photoDate{}},
		{"photo.jpg", "media-source://media_source/photos/2018/02/30/photo.jpg", photoDate{}},
		{"photo.jpg", "media-source://media_source/photos/family/photo.jpg", photoDate{}},
	}
	for _, tc := range cases {
		got := parsePhotoDate(tc.title, tc.id, "")
		if got != tc.want {
			t.Errorf("parsePhotoDate(%q, %q) = %+v, want %+v", tc.title, tc.id, got, tc.want)
		}
	}

	// ISO timestamps from Immich search responses.
	var a immichAsset
	a.LocalDateTime = "2017-11-03T15:04:05.000Z"
	a.FileCreatedAt = "2017-11-04T00:00:00Z"
	if got := a.takenDate(); got != (photoDate{2017, 11, 3}) {
		t.Errorf("immichAsset.takenDate() = %+v, want 2017-11-03", got)
	}
	a.LocalDateTime = ""
	a.Exif.Taken = "2016:08:21 10:11:12"
	if got := a.takenDate(); got != (photoDate{2016, 8, 21}) {
		t.Errorf("immichAsset.takenDate(exif) = %+v, want 2016-08-21", got)
	}
}

func TestImmichPhotosWithDates(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/search/metadata" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"assets":{"items":[
			{"id":"11111111-1111-1111-1111-111111111111","type":"IMAGE","localDateTime":"2019-05-12T08:30:00.000Z"},
			{"id":"22222222-2222-2222-2222-222222222222","type":"IMAGE","fileCreatedAt":"2021-05-12T12:00:00Z"},
			{"id":"33333333-3333-3333-3333-333333333333","type":"VIDEO","localDateTime":"2018-05-12T08:30:00Z"}
		],"nextPage":null}}`))
	}))
	t.Cleanup(srv.Close)

	oldClient := immichClient
	immichClient = srv.Client()
	t.Cleanup(func() { immichClient = oldClient })

	photos, dates, err := immichPhotosWithDates(context.Background(), config.Immich{Server: srv.URL, Key: "k"}, ImmichAll, immichFilter{}, 100)
	if err != nil {
		t.Fatalf("immichPhotosWithDates: %v", err)
	}
	if len(photos) != 2 {
		t.Fatalf("got %d photos, want 2 (video skipped)", len(photos))
	}
	if d := dates[immichAssetPrefix+"11111111-1111-1111-1111-111111111111"]; d != (photoDate{2019, 5, 12}) {
		t.Errorf("asset 1 date = %+v, want 2019-05-12", d)
	}
	if d := dates[immichAssetPrefix+"22222222-2222-2222-2222-222222222222"]; d != (photoDate{2021, 5, 12}) {
		t.Errorf("asset 2 date = %+v, want 2021-05-12", d)
	}
}

func TestSelectMemoriesTodayWeekAndYearEnds(t *testing.T) {
	entry := func(id string, y, m, d int) slideshowEntry {
		return slideshowEntry{Media: testPhoto(id), Date: photoDate{Year: y, Month: m, Day: d}}
	}

	// Four or more exact-day photos stay exact-day only (newest first), ignoring current year and month-only.
	today := time.Date(2026, 5, 12, 9, 0, 0, 0, time.Local)
	entries := []slideshowEntry{
		entry("today-this-year", 2026, 5, 12), // current year excluded
		entry("month-only", 2020, 5, 0),       // no day excluded
		entry("exact-2015", 2015, 5, 12),
		entry("exact-2023", 2023, 5, 12),
		entry("exact-2019", 2019, 5, 12),
		entry("exact-2021", 2021, 5, 12),
		entry("nearby-2022", 2022, 5, 13), // within ±3 days, must NOT be pulled in when >=4 exact
	}
	got := selectMemories(entries, today)
	if len(got) != 4 {
		t.Fatalf("got %d memories, want 4 exact", len(got))
	}
	wantIDs := []string{"exact-2023", "exact-2021", "exact-2019", "exact-2015"}
	wantYears := []int{3, 5, 7, 11}
	for i, m := range got {
		if m.Entry.Media.ID != wantIDs[i] || m.YearsAgo != wantYears[i] {
			t.Errorf("match[%d] = (%s, %d), want (%s, %d)", i, m.Entry.Media.ID, m.YearsAgo, wantIDs[i], wantYears[i])
		}
	}

	// Fewer than 4 exact widens to ±3 days in earlier years, with exact-day matches first.
	few := []slideshowEntry{
		entry("exact-2020", 2020, 5, 12),
		entry("near-minus3", 2019, 5, 9),
		entry("near-plus3", 2022, 5, 15),
		entry("too-far", 2022, 5, 16),
		entry("this-year-near", 2026, 5, 10),
	}
	gotFew := selectMemories(few, today)
	if len(gotFew) != 3 {
		t.Fatalf("widened got %d memories, want 3", len(gotFew))
	}
	if gotFew[0].Entry.Media.ID != "exact-2020" || gotFew[1].Entry.Media.ID != "near-plus3" || gotFew[2].Entry.Media.ID != "near-minus3" {
		t.Errorf("widened order = %s, %s, %s", gotFew[0].Entry.Media.ID, gotFew[1].Entry.Media.ID, gotFew[2].Entry.Media.ID)
	}

	// Year-end boundary (Jan 1, 2026): Dec 30, 2025 is 2 days ago (not an earlier year memory!),
	// while Dec 30, 2024 is 1 year ago and Jan 3, 2024 is 2 years ago.
	jan1 := time.Date(2026, 1, 1, 8, 0, 0, 0, time.Local)
	wrapEntries := []slideshowEntry{
		entry("two-days-ago", 2025, 12, 30),
		entry("dec30-2024", 2024, 12, 30),
		entry("jan1-2025", 2025, 1, 1),
		entry("jan3-2024", 2024, 1, 3),
		entry("dec28-2024", 2024, 12, 28), // 4 days before Jan 1 -> outside ±3
	}
	gotJan1 := selectMemories(wrapEntries, jan1)
	var janIDs []string
	for _, m := range gotJan1 {
		janIDs = append(janIDs, m.Entry.Media.ID)
		if m.YearsAgo < 1 {
			t.Errorf("memory %s had YearsAgo=%d", m.Entry.Media.ID, m.YearsAgo)
		}
	}
	if slices.Contains(janIDs, "two-days-ago") {
		t.Errorf("Dec 30 of previous calendar year (2 days ago) leaked into Jan 1 memories: %v", janIDs)
	}
	if slices.Contains(janIDs, "dec28-2024") {
		t.Errorf("Dec 28 (4 days away) leaked into Jan 1 memories: %v", janIDs)
	}
	for _, want := range []string{"jan1-2025", "dec30-2024", "jan3-2024"} {
		if !slices.Contains(janIDs, want) {
			t.Errorf("Jan 1 memories missing %s (got %v)", want, janIDs)
		}
	}

	// Other side of year end (Dec 30, 2026): Jan 1, 2026 is ~1 year ago (same year as today but
	// corresponds to Jan 1, 2027 - 1 year), while Dec 31, 2025 is 1 year ago.
	dec30 := time.Date(2026, 12, 30, 8, 0, 0, 0, time.Local)
	decEntries := []slideshowEntry{
		entry("jan1-2026", 2026, 1, 1),
		entry("jan2-2025", 2025, 1, 2),
		entry("dec31-2025", 2025, 12, 31),
		entry("dec30-2026", 2026, 12, 30), // today, excluded
	}
	gotDec := selectMemories(decEntries, dec30)
	var decIDs []string
	for _, m := range gotDec {
		decIDs = append(decIDs, m.Entry.Media.ID)
	}
	if slices.Contains(decIDs, "dec30-2026") {
		t.Errorf("today leaked into Dec 30 memories: %v", decIDs)
	}
	for _, want := range []string{"jan1-2026", "dec31-2025", "jan2-2025"} {
		if !slices.Contains(decIDs, want) {
			t.Errorf("Dec 30 memories missing %s (got %v)", want, decIDs)
		}
	}
}

func TestMemoriesDueSchedule(t *testing.T) {
	day := "2026-05-12"
	at459 := time.Date(2026, 5, 12, 4, 59, 0, 0, time.Local)
	at500 := time.Date(2026, 5, 12, 5, 0, 0, 0, time.Local)
	at530 := time.Date(2026, 5, 12, 5, 30, 0, 0, time.Local)
	at601 := time.Date(2026, 5, 12, 6, 1, 0, 0, time.Local)
	nextMorning := time.Date(2026, 5, 13, 5, 5, 0, 0, time.Local)

	if memoriesDue(at459, "", false, time.Time{}) {
		t.Error("memoriesDue returned true before 05:00 local")
	}
	if !memoriesDue(at500, "", false, time.Time{}) {
		t.Error("memoriesDue returned false on first look at 05:00 local")
	}
	if memoriesDue(at530, day, true, at500) {
		t.Error("memoriesDue returned true 30 min after morning run")
	}
	if !memoriesDue(at601, day, true, at500) {
		t.Error("memoriesDue returned false over an hour after last run")
	}
	if !memoriesDue(nextMorning, day, true, at601) {
		t.Error("memoriesDue did not reset for the next morning")
	}
}

func TestCollageLayoutPagingAndComposition(t *testing.T) {
	// Rectangular screen (Show 5): verify layout for counts 2..6 and orientation choice for 3 and 5.
	w, h := 960, 480
	for _, tc := range []struct {
		name    string
		aspects []float64
	}{
		{"2-photos", []float64{1.5, 1.5}},
		{"3-landscape-lead", []float64{1.5, 1.5, 1.5}},
		{"3-portrait-lead", []float64{0.66, 1.5, 1.5}},
		{"4-grid", []float64{1.5, 1.5, 1.5, 1.5}},
		{"5-landscape", []float64{1.5, 1.5, 1.5, 1.5, 1.5}},
		{"5-portrait", []float64{0.66, 0.7, 0.75, 1.5, 1.5}},
		{"6-mosaic", []float64{1.5, 1.5, 1.5, 1.5, 1.5, 1.5}},
	} {
		tiles := collageLayout(w, h, false, tc.aspects)
		if len(tiles) != len(tc.aspects) {
			t.Fatalf("%s: got %d tiles, want %d", tc.name, len(tiles), len(tc.aspects))
		}
		panel := image.Rect(0, 0, w, h)
		for i, rc := range tiles {
			if rc.Empty() || !rc.In(panel) {
				t.Errorf("%s: tile %d (%v) empty or outside panel %v", tc.name, i, rc, panel)
			}
			if rc.Min.Y < collageStripHeight(h, false) {
				t.Errorf("%s: tile %d (%v) overlaps title strip", tc.name, i, rc)
			}
			for j := i + 1; j < len(tiles); j++ {
				if !rc.Intersect(tiles[j]).Empty() {
					t.Errorf("%s: tiles %d and %d overlap (%v vs %v)", tc.name, i, j, rc, tiles[j])
				}
			}
		}
	}
	// Orientation affects 3-photo split width and 5-photo arrangement.
	land3 := collageLayout(w, h, false, []float64{1.5, 1.5, 1.5})
	port3 := collageLayout(w, h, false, []float64{0.66, 1.5, 1.5})
	if port3[0].Dx() >= land3[0].Dx() {
		t.Errorf("portrait lead width (%d) should be narrower than landscape lead (%d)", port3[0].Dx(), land3[0].Dx())
	}
	land5 := collageLayout(w, h, false, []float64{1.5, 1.5, 1.5, 1.5, 1.5})
	port5 := collageLayout(w, h, false, []float64{0.66, 0.7, 0.75, 1.5, 1.5})
	if port5[0].Dy() <= land5[0].Dy() {
		t.Errorf("portrait 5-photo lead height (%d) should be taller than 2-over-3 (%d)", port5[0].Dy(), land5[0].Dy())
	}

	// Round screen (Spot 480×480): two halves side by side under the title, whatever the count.
	for _, n := range []int{2, 3} {
		tiles := collageLayout(480, 480, true, make([]float64, n))
		if len(tiles) != 2 {
			t.Fatalf("spot %d: got %d tiles, want 2", n, len(tiles))
		}
		if tiles[1].Min.X <= tiles[0].Max.X || tiles[0].Min.Y != tiles[1].Min.Y || tiles[0].Max.Y != 480 {
			t.Errorf("spot %d: want left and right halves down to the bottom, got %v", n, tiles)
		}
	}

	// Paging: every memory appears in a collage exactly once, followed by every memory as a single.
	for _, round := range []bool{false, true} {
		maxN := 14
		if round {
			maxN = 8
		}
		for n := 1; n <= maxN; n++ {
			var matches []memoryMatch
			for i := range n {
				id := fmt.Sprintf("m-%02d", i)
				matches = append(matches, memoryMatch{
					Entry:    slideshowEntry{Media: testPhoto(id), Date: photoDate{2024 - i%5, 5, 12}},
					YearsAgo: 2 + i%5,
				})
			}
			queue := buildMemoryQueue(matches, round)
			inCollage := make(map[string]int)
			inSingle := make(map[string]int)
			seenSingle := false
			for _, slide := range queue {
				if slide.Collage {
					if seenSingle {
						t.Fatalf("round=%v n=%d: collage appeared after singles", round, n)
					}
					if len(slide.Entries) < 2 {
						t.Fatalf("round=%v n=%d: collage has only %d photo", round, n, len(slide.Entries))
					}
					for _, e := range slide.Entries {
						inCollage[e.Media.ID]++
					}
				} else {
					seenSingle = true
					if len(slide.Entries) != 1 {
						t.Fatalf("round=%v n=%d: single slide has %d entries", round, n, len(slide.Entries))
					}
					inSingle[slide.Entries[0].Media.ID]++
				}
			}
			for _, m := range matches {
				id := m.Entry.Media.ID
				want := 1
				if round && n%2 == 1 && n >= 3 && id == matches[n-2].Entry.Media.ID {
					want = 2 // the last Spot pair takes the photo before the odd one out again
				}
				if n >= 2 && inCollage[id] != want {
					t.Errorf("round=%v n=%d: %s appeared in %d collages, want %d", round, n, id, inCollage[id], want)
				}
				if n == 1 && len(inCollage) != 0 {
					t.Errorf("round=%v n=1: expected no collages", round)
				}
				if inSingle[id] != 1 {
					t.Errorf("round=%v n=%d: %s appeared as single %d times, want 1", round, n, id, inSingle[id])
				}
			}
		}
	}

	// Composition: drops broken photo, clips Spot corners to black, and formats CollageTitle.
	solid := func(c color.RGBA, pw, ph int) *image.RGBA {
		img := image.NewRGBA(image.Rect(0, 0, pw, ph))
		for y := range ph {
			for x := range pw {
				img.SetRGBA(x, y, c)
			}
		}
		return img
	}
	img, used, rects, err := composeCollage([]string{"ok1", "bad", "ok2"}, 480, 480, true, func(id string) (image.Image, error) {
		if id == "bad" {
			return nil, errors.New("corrupt")
		}
		return solid(color.RGBA{200, 100, 50, 255}, 300, 200), nil
	})
	if err != nil {
		t.Fatalf("composeCollage: %v", err)
	}
	if !slices.Equal(used, []string{"ok1", "ok2"}) || len(rects) != 2 {
		t.Fatalf("composeCollage used=%v rects=%d", used, len(rects))
	}
	// Corner outside the inscribed circle must be clipped black.
	if got := img.RGBAAt(2, 2); got != (color.RGBA{0, 0, 0, 255}) {
		t.Errorf("spot collage corner = %v, want black", got)
	}
	if title := CollageTitle("en", []int{2023, 2018, 2015}); title != "On this day · 2023 · 2018 · 2015" {
		t.Errorf("CollageTitle = %q", title)
	}
}

func TestGatherSkipsHiddenPhotosAndFolders(t *testing.T) {
	root := "media-source://media_source/photos/."
	secretFolder := "media-source://media_source/photos/Secret"
	keepFolder := "media-source://media_source/photos/Trips"
	hiddenPic := "media-source://media_source/photos/Trips/hide.jpg"
	keepPic := "media-source://media_source/photos/Trips/keep.jpg"

	tree := map[string]hass.Media{
		root: {
			Title: "photos", ID: root, CanExpand: true,
			Children: []hass.Media{
				testFolder("Secret", secretFolder),
				testFolder("Trips", keepFolder),
			},
		},
		secretFolder: {
			Title: "Secret", ID: secretFolder, CanExpand: true,
			Children: []hass.Media{testPhoto("media-source://media_source/photos/Secret/private.jpg")},
		},
		keepFolder: {
			Title: "Trips", ID: keepFolder, CanExpand: true,
			Children: []hass.Media{testPhoto(hiddenPic), testPhoto(keepPic)},
		},
	}
	requested := fakeBrowseTreeHA(t, tree)

	photos, scan, err := gatherSlideshowScan(config.Slideshow{
		Source: root,
		Hidden: []string{secretFolder, hiddenPic},
	})
	if err != nil {
		t.Fatalf("gatherSlideshowScan: %v", err)
	}
	if len(photos) != 1 || photos[0].ID != keepPic {
		t.Fatalf("gathered %v, want only %s", photos, keepPic)
	}
	if slices.Contains(requested(), secretFolder) {
		t.Errorf("hidden folder %s was walked into", secretFolder)
	}
	if scan.LeftOut != 1 {
		t.Errorf("scan.LeftOut = %d, want 1", scan.LeftOut)
	}

	// HiddenItemDisplay extracts readable item name and containing folder.
	name, folder := HiddenItemDisplay(hiddenPic)
	if name != "hide.jpg" || folder != "photos/Trips" {
		t.Errorf("HiddenItemDisplay(%q) = (%q, %q), want (hide.jpg, photos/Trips)", hiddenPic, name, folder)
	}
}

func TestHideAndUnhideSlideshowItems(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	f.Restore(config.Get())

	p1 := "media-source://media_source/photos/Trips/p1.jpg"
	p2 := "media-source://media_source/photos/Trips/p2.jpg"
	p3 := "media-source://media_source/photos/Home/p3.jpg"
	trips := "media-source://media_source/photos/Trips"
	homeDir := "media-source://media_source/photos/Home"

	f.mu.Lock()
	f.slideshow.entries = []slideshowEntry{
		{Media: testPhoto(p1), Folder: trips},
		{Media: testPhoto(p2), Folder: trips},
		{Media: testPhoto(p3), Folder: homeDir},
	}
	f.slideshow.children = []hass.Media{testPhoto(p1), testPhoto(p2), testPhoto(p3)}
	f.slideshow.photoFolders = map[string]string{p1: trips, p2: trips, p3: homeDir}
	f.mu.Unlock()

	f.hideSlideshowItem(p1, false)
	if !slices.Equal(f.SlideshowHidden(), []string{p1}) {
		t.Fatalf("hidden after photo hide = %v", f.SlideshowHidden())
	}
	f.mu.Lock()
	leftAfterPhoto := len(f.slideshow.children)
	f.mu.Unlock()
	if leftAfterPhoto != 2 {
		t.Errorf("in-memory children = %d, want 2", leftAfterPhoto)
	}

	f.hideSlideshowItem(trips, false)
	f.mu.Lock()
	leftAfterFolder := len(f.slideshow.children)
	remainingID := ""
	if leftAfterFolder == 1 {
		remainingID = f.slideshow.children[0].ID
	}
	f.mu.Unlock()
	if leftAfterFolder != 1 || remainingID != p3 {
		t.Errorf("after hiding folder: left=%d (%s), want only %s", leftAfterFolder, remainingID, p3)
	}

	f.UnhideSlideshowItem(p1)
	if !slices.Equal(f.SlideshowHidden(), []string{trips}) {
		t.Errorf("hidden after unhide one = %v, want [%s]", f.SlideshowHidden(), trips)
	}
	f.UnhideAllSlideshow()
	if len(f.SlideshowHidden()) != 0 {
		t.Errorf("hidden after unhide all = %v, want empty", f.SlideshowHidden())
	}
}

func TestGatherMultipleSources(t *testing.T) {
	srcA := "media-source://media_source/family/."
	srcB := "media-source://media_source/trips/."
	tree := map[string]hass.Media{
		srcA: {
			Title: "family", ID: srcA, CanExpand: true,
			Children: []hass.Media{
				testPhoto("media-source://media_source/family/a1.jpg"),
				testFolder("Private", "media-source://media_source/family/Private"),
			},
		},
		"media-source://media_source/family/Private": {
			Title: "Private", ID: "media-source://media_source/family/Private", CanExpand: true,
			Children: []hass.Media{testPhoto("media-source://media_source/family/Private/skipA.jpg")},
		},
		srcB: {
			Title: "trips", ID: srcB, CanExpand: true,
			Children: []hass.Media{
				testPhoto("media-source://media_source/trips/b1.jpg"),
				testPhoto("media-source://media_source/trips/b2.jpg"),
				testFolder("Private", "media-source://media_source/trips/Private"),
			},
		},
		"media-source://media_source/trips/Private": {
			Title: "Private", ID: "media-source://media_source/trips/Private", CanExpand: true,
			Children: []hass.Media{testPhoto("media-source://media_source/trips/Private/skipB.jpg")},
		},
	}
	requested := fakeBrowseTreeHA(t, tree)

	photos, scan, err := gatherSlideshowScan(config.Slideshow{
		Source:  srcA,
		Sources: []string{srcB, srcA}, // duplicate primary ignored
		Exclude: []string{"Private"},  // relative exclude applies to each source
	})
	if err != nil {
		t.Fatalf("gatherSlideshowScan: %v", err)
	}
	if len(photos) != 3 {
		t.Fatalf("got %d photos (%v), want 3", len(photos), photos)
	}
	if scan.Photos != 3 || scan.Folders != 2 || scan.LeftOut != 2 {
		t.Errorf("scan = %+v, want Photos=3 Folders=2 LeftOut=2", scan)
	}
	for _, r := range requested() {
		if strings.HasSuffix(r, "/Private") {
			t.Errorf("excluded folder %s was walked", r)
		}
	}
}

func TestTextEntity255CharGuardForExcludeAndSources(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	f := Get()
	f.Restore(config.Get())

	// Check new entities are registered on screen builds.
	var textIDs, switchIDs []string
	for _, e := range f.Entities() {
		switch ent := e.(type) {
		case *esphome.Text:
			textIDs = append(textIDs, ent.ObjectID)
		case *esphome.Switch:
			switchIDs = append(switchIDs, ent.ObjectID)
		}
	}
	if got := slices.Contains(textIDs, "slideshow_sources"); got != hasScreen {
		t.Errorf("slideshow_sources present=%v, want %v", got, hasScreen)
	}
	if got := slices.Contains(switchIDs, "slideshow_memories"); got != hasScreen {
		t.Errorf("slideshow_memories present=%v, want %v", got, hasScreen)
	}

	// Build an exclude list whose formatted string exceeds 255 bytes.
	var longEx []string
	for i := range 25 {
		longEx = append(longEx, fmt.Sprintf("2026/folder-number-%02d", i))
	}
	fullEx := FormatSlideshowExcludes(longEx)
	if len(fullEx) <= slideshowTextMax {
		t.Fatalf("test fixture exclude string too short: %d bytes", len(fullEx))
	}
	f.SetSlideshowExclude(longEx)
	shownEx := haTextTruncate(fullEx)
	if len(shownEx) > slideshowTextMax || !strings.HasSuffix(shownEx, haTextEllipsis) || !utf8.ValidString(shownEx) {
		t.Fatalf("haTextTruncate invalid: len=%d suffix=%v valid=%v", len(shownEx), strings.HasSuffix(shownEx, haTextEllipsis), utf8.ValidString(shownEx))
	}
	// Home Assistant echoing the truncated value back must NOT overwrite the full stored list.
	f.slideshowExcludeTxt.OnCommand(shownEx)
	if !slices.Equal(config.Get().Home.Slideshow.Exclude, longEx) {
		t.Fatalf("echoed truncated exclude overwrote stored list: got %d entries, want %d", len(config.Get().Home.Slideshow.Exclude), len(longEx))
	}
	// An intentional edit from Home Assistant still takes effect.
	f.slideshowExcludeTxt.OnCommand("Private, Receipts")
	if !slices.Equal(config.Get().Home.Slideshow.Exclude, []string{"Private", "Receipts"}) {
		t.Fatalf("explicit exclude command did not update: %v", config.Get().Home.Slideshow.Exclude)
	}

	// Same guard for slideshow_sources.
	var longSrc []string
	for i := range 10 {
		longSrc = append(longSrc, fmt.Sprintf("media-source://media_source/photos/album-%02d", i))
	}
	fullSrc := FormatSlideshowSources(longSrc)
	if len(fullSrc) <= slideshowTextMax {
		t.Fatalf("test fixture sources string too short: %d bytes", len(fullSrc))
	}
	f.SetSlideshowSources(longSrc)
	shownSrc := haTextTruncate(fullSrc)
	if len(shownSrc) > slideshowTextMax || !strings.HasSuffix(shownSrc, haTextEllipsis) {
		t.Fatalf("haTextTruncate(sources) invalid: len=%d", len(shownSrc))
	}
	f.slideshowSourcesTxt.OnCommand(shownSrc)
	if !slices.Equal(config.Get().Home.Slideshow.Sources, longSrc) {
		t.Fatalf("echoed truncated sources overwrote stored list: got %d entries, want %d", len(config.Get().Home.Slideshow.Sources), len(longSrc))
	}
	f.slideshowSourcesTxt.OnCommand("media-source://media_source/a, media-source://media_source/b")
	if !slices.Equal(config.Get().Home.Slideshow.Sources, []string{"media-source://media_source/a", "media-source://media_source/b"}) {
		t.Fatalf("explicit sources command did not update: %v", config.Get().Home.Slideshow.Sources)
	}
}

func TestALeapDayPhotoIsRememberedOnFeb28InOtherYears(t *testing.T) {
	leap := slideshowEntry{Media: testPhoto("leap"), Date: photoDate{2024, 2, 29}}
	got := selectMemories([]slideshowEntry{leap}, time.Date(2027, 2, 28, 9, 0, 0, 0, time.Local))
	if len(got) != 1 || !got[0].Exact || got[0].YearsAgo != 3 {
		t.Fatalf("Feb 28 2027: got %+v, want the Feb 29 2024 photo as exact, 3 years ago", got)
	}
	if got := selectMemories([]slideshowEntry{leap}, time.Date(2028, 2, 28, 9, 0, 0, 0, time.Local)); len(got) == 1 && got[0].Exact {
		t.Errorf("Feb 28 2028 (a leap year): the Feb 29 photo should wait for its own day")
	}
}

func TestTheSetupBoxKeepsAnExcludeWithACommaWhole(t *testing.T) {
	got := ParseSlideshowExcludeLines("2019/Trips, Summer\r\n/Old/\n")
	if !slices.Equal(got, []string{"2019/Trips, Summer", "Old"}) {
		t.Errorf("got %q", got)
	}
}

// blockingImmich serves wide1, wide2 and wide3 and pauses a chosen asset fetch until release is
// called, signaling started once the request reaches the server.
func blockingImmich(t *testing.T) (string, func(id string) (started <-chan struct{}, release func())) {
	t.Helper()
	photos := map[string][]byte{
		wide1: solidJPEG(t, 400, 300, color.RGBA{30, 200, 30, 255}),
		wide2: solidJPEG(t, 400, 300, color.RGBA{30, 30, 200, 255}),
		wide3: solidJPEG(t, 400, 300, color.RGBA{200, 30, 30, 255}),
		tallA: solidJPEG(t, 300, 400, red),
	}
	var mu sync.Mutex
	var blockID string
	var started, release chan struct{}
	arm := func(id string) (<-chan struct{}, func()) {
		s := make(chan struct{})
		r := make(chan struct{})
		mu.Lock()
		blockID, started, release = id, s, r
		mu.Unlock()
		var once sync.Once
		return s, func() { once.Do(func() { close(r) }) }
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("size") != "preview" {
			http.NotFound(w, r)
			return
		}
		id := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/assets/"), "/thumbnail")
		mu.Lock()
		var s, rel chan struct{}
		if blockID != "" && id == blockID {
			s, rel = started, release
			blockID = ""
		}
		mu.Unlock()
		if s != nil {
			close(s)
			<-rel
		}
		if b, ok := photos[id]; ok {
			_, _ = w.Write(b)
			return
		}
		http.NotFound(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL, arm
}

// Hiding a photo bumps slideshowGen so a showSeen fetch in flight drops its result instead of
// putting the just-hidden photo back on screen with a stale history position, while hiding the
// photo on screen still moves on to the next one.
func TestHideDropsInFlightShowSeen(t *testing.T) {
	letLoopback(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	srvURL, arm := blockingImmich(t)
	if err := config.Set().Home().Immich(config.Immich{Server: srvURL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Home().Slideshow(config.Slideshow{
		Source:  ImmichAll,
		Mode:    config.SlideshowScreensaver,
		InOrder: true,
	}); err != nil {
		t.Fatal(err)
	}
	f := &Feature{}
	f.buildSlideshowSelect()
	f.slideshow.children = []hass.Media{mediaOf(wide1), mediaOf(wide2), mediaOf(wide3)}
	f.slideshow.browsed = time.Now()

	f.advanceSlideshow()
	due(f)
	f.advanceSlideshow()
	if got := shownNow(f); !slices.Equal(got, []string{wide2}) {
		t.Fatalf("shown %v, want [%s]", got, wide2)
	}

	forgetReady(f)
	started, release := arm(wide1)
	defer release()
	done := make(chan bool, 1)
	go func() {
		slideshowStep.Lock()
		defer slideshowStep.Unlock()
		done <- f.showSeen(-1)
	}()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("showSeen did not start fetching the earlier photo")
	}

	f.hideSlideshowItem(immichAssetPrefix+wide1, false)
	release()

	if ok := <-done; ok {
		t.Error("showSeen committed a photo hidden while its fetch was in flight")
	}
	if got := shownNow(f); !slices.Equal(got, []string{wide2}) {
		t.Errorf("shown %v after dropping stale showSeen, want [%s]", got, wide2)
	}
	f.mu.Lock()
	histLen, pos := len(f.slideshow.hist), f.slideshow.pos
	f.mu.Unlock()
	if histLen != 1 || pos != 0 {
		t.Errorf("history len=%d pos=%d after hide, want len=1 pos=0", histLen, pos)
	}

	// Hiding the photo on screen with advanceNow still moves on to the next photo.
	f.HideSlideshowPhoto(immichAssetPrefix + wide2)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if slices.Equal(shownNow(f), []string{wide3}) {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Errorf("HideSlideshowPhoto did not move on to %s: shown=%v", wide3, shownNow(f))
}

// showMemorySlide rechecks slideshowGen, Memories and Hidden after fetching so a collage or single
// memory slide whose source changed, whose Memories setting was turned off, or whose photo was
// hidden in flight is dropped.
func TestShowMemorySlideRechecksAfterFetch(t *testing.T) {
	setup := func(t *testing.T, slide memorySlide) (*Feature, func(id string) (<-chan struct{}, func())) {
		t.Helper()
		letLoopback(t)
		config.Use(filepath.Join(t.TempDir(), "state.json"))
		srvURL, arm := blockingImmich(t)
		if err := config.Set().Home().Immich(config.Immich{Server: srvURL, Key: testKey}); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Home().Slideshow(config.Slideshow{
			Source:   ImmichAll,
			Mode:     config.SlideshowScreensaver,
			InOrder:  true,
			Memories: true,
		}); err != nil {
			t.Fatal(err)
		}
		f := &Feature{}
		f.buildSlideshowSelect()
		f.slideshow.children = []hass.Media{mediaOf(wide1), mediaOf(wide2)}
		f.slideshow.browsed = time.Now()
		f.slideshow.memoriesQueue = []memorySlide{slide}
		return f, arm
	}

	collageSlide := memorySlide{
		Collage: true,
		Entries: []slideshowEntry{
			{Media: mediaOf(wide1), Folder: ImmichAll},
			{Media: mediaOf(wide2), Folder: ImmichAll},
		},
		Years: []int{2023, 2021},
	}
	singleSlide := memorySlide{
		Collage:  false,
		Entries:  []slideshowEntry{{Media: mediaOf(wide1), Folder: ImmichAll}},
		YearsAgo: 3,
	}

	cases := []struct {
		name   string
		slide  memorySlide
		mutate func(t *testing.T, f *Feature)
	}{
		{
			name:  "collage dropped when generation changes",
			slide: collageSlide,
			mutate: func(t *testing.T, f *Feature) {
				f.SetSlideshowSource(LocalPhotos)
			},
		},
		{
			name:  "collage dropped when memories turned off",
			slide: collageSlide,
			mutate: func(t *testing.T, f *Feature) {
				f.SetSlideshowMemories(false)
			},
		},
		{
			name:  "collage dropped when photo hidden",
			slide: collageSlide,
			mutate: func(t *testing.T, f *Feature) {
				s := config.Get().Home.Slideshow
				s.Hidden = []string{immichAssetPrefix + wide2}
				if err := config.Set().Home().Slideshow(s); err != nil {
					t.Fatal(err)
				}
			},
		},
		{
			name:  "single memory dropped when generation changes",
			slide: singleSlide,
			mutate: func(t *testing.T, f *Feature) {
				f.SetSlideshowSource(LocalPhotos)
			},
		},
		{
			name:  "single memory dropped when memories turned off",
			slide: singleSlide,
			mutate: func(t *testing.T, f *Feature) {
				f.SetSlideshowMemories(false)
			},
		},
		{
			name:  "single memory dropped when photo hidden",
			slide: singleSlide,
			mutate: func(t *testing.T, f *Feature) {
				s := config.Get().Home.Slideshow
				s.Hidden = []string{immichAssetPrefix + wide1}
				if err := config.Set().Home().Slideshow(s); err != nil {
					t.Fatal(err)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			f, arm := setup(t, tc.slide)
			started, release := arm(wide1)
			defer release()
			h := config.Get().Home.Slideshow
			done := make(chan bool, 1)
			go func() {
				done <- f.advanceMemory(h, time.Now())
			}()
			select {
			case <-started:
			case <-time.After(2 * time.Second):
				t.Fatal("showMemorySlide did not start fetching")
			}
			tc.mutate(t, f)
			release()
			if ok := <-done; ok {
				t.Errorf("%s: showMemorySlide committed stale result", tc.name)
			}
			f.mu.Lock()
			img, shown, years := f.slideshow.image, slices.Clone(f.slideshow.shown), slices.Clone(f.slideshow.collageYears)
			f.mu.Unlock()
			if img != nil || len(shown) != 0 || len(years) != 0 {
				t.Errorf("%s: stale memory written to screen (img=%v shown=%v years=%v)", tc.name, img != nil, shown, years)
			}
		})
	}

	// Unchanged: both collage and single memory slides still commit normally.
	for _, tc := range []struct {
		name  string
		slide memorySlide
	}{
		{"collage commits when unchanged", collageSlide},
		{"single memory commits when unchanged", singleSlide},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, _ := setup(t, tc.slide)
			if !f.advanceMemory(config.Get().Home.Slideshow, time.Now()) {
				t.Fatalf("%s: expected memory slide to show", tc.name)
			}
			if len(shownNow(f)) == 0 {
				t.Errorf("%s: nothing shown", tc.name)
			}
		})
	}
}

// An Immich source failing during gatherSlideshowFull counts in scan.Failed so ensureSlideshowGathered
// schedules a partialRetry instead of waiting browseEvery.
func TestGatherImmichFailureCountsTowardPartialRetry(t *testing.T) {
	letLoopback(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	oldDir := PhotosDir
	PhotosDir = t.TempDir()
	t.Cleanup(func() { PhotosDir = oldDir })
	if err := os.WriteFile(filepath.Join(PhotosDir, "ok.jpg"), solidJPEG(t, 40, 30, red), 0o600); err != nil {
		t.Fatal(err)
	}
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "immich down", http.StatusInternalServerError)
	}))
	t.Cleanup(failSrv.Close)
	if err := config.Set().Home().Immich(config.Immich{Server: failSrv.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	h := config.Slideshow{
		Source:  LocalPhotos,
		Sources: []string{ImmichAll},
		Mode:    config.SlideshowBackground,
	}
	if err := config.Set().Home().Slideshow(h); err != nil {
		t.Fatal(err)
	}

	entries, scan, err := gatherSlideshowFull(h)
	if err != nil {
		t.Fatalf("gatherSlideshowFull: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("got %d entries, want 1 local photo", len(entries))
	}
	if scan.Failed != 1 {
		t.Errorf("scan.Failed = %d, want 1", scan.Failed)
	}

	f := &Feature{}
	if !f.ensureSlideshowGathered(h) {
		t.Fatal("ensureSlideshowGathered returned false")
	}
	f.mu.Lock()
	age := time.Since(f.slideshow.browsed)
	f.mu.Unlock()
	if age < browseEvery-2*partialRetry {
		t.Errorf("browsed age = %v, want ~%v for partialRetry", age, browseEvery-partialRetry)
	}
}

// A photo hidden while the library is being walked again does not throw the walk away: the walk's
// generation stays, and keepGathered leaves the hidden photo out of what it keeps.
func TestHideKeepsAWalkUnderWay(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	sources := []string{"media-source://media_source/local/photos"}
	if err := config.Set().Home().Slideshow(config.Slideshow{
		Source: sources[0],
		Mode:   config.SlideshowScreensaver,
	}); err != nil {
		t.Fatal(err)
	}
	f := &Feature{}
	f.buildSlideshowSelect()
	a, b := sources[0]+"/a.jpg", sources[0]+"/b.jpg"
	f.slideshow.children = []hass.Media{{ID: a}, {ID: b}}
	f.slideshow.browsed = time.Now()

	f.mu.Lock()
	gen := f.slideshowGen
	f.mu.Unlock()
	walked := allSlideshowSources(config.Get().Home.Slideshow)
	f.HideSlideshowPhoto(a)
	f.mu.Lock()
	moved := f.slideshowGen != gen
	f.mu.Unlock()
	if moved {
		t.Fatal("hiding a photo moved the walk's generation")
	}
	if !f.keepGathered(gen, walked, []slideshowEntry{{Media: hass.Media{ID: a}}, {Media: hass.Media{ID: b}}}, false) {
		t.Fatal("the walk under way was thrown away by a hide")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range f.slideshow.children {
		if m.ID == a {
			t.Error("the hidden photo came back with the walk")
		}
	}
}

// The Immich server changed while a memory slide fetches ends the look: the next queued slide, the
// server before's, is not fetched, and the queue goes.
func TestImmichResetStopsTheMemoryQueue(t *testing.T) {
	letLoopback(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	srvURL, arm := blockingImmich(t)
	if err := config.Set().Home().Immich(config.Immich{Server: srvURL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().Home().Slideshow(config.Slideshow{
		Source: ImmichAll, Mode: config.SlideshowScreensaver, InOrder: true, Memories: true,
	}); err != nil {
		t.Fatal(err)
	}
	f := &Feature{}
	f.buildSlideshowSelect()
	f.slideshow.children = []hass.Media{mediaOf(wide1), mediaOf(wide2)}
	f.slideshow.browsed = time.Now()
	f.slideshow.memoriesQueue = []memorySlide{
		{Entries: []slideshowEntry{{Media: mediaOf(wide1), Folder: ImmichAll}}, YearsAgo: 3},
		{Entries: []slideshowEntry{{Media: mediaOf(wide2), Folder: ImmichAll}}, YearsAgo: 2},
	}
	started1, release1 := arm(wide1)
	defer release1()
	done := make(chan bool, 1)
	go func() { done <- f.advanceMemory(config.Get().Home.Slideshow, time.Now()) }()
	select {
	case <-started1:
	case <-time.After(2 * time.Second):
		t.Fatal("the first memory slide did not start fetching")
	}
	f.ResetImmich()
	// The next slide's photo is held back too, so a fetch of it shows here rather than finishing.
	started2, release2 := arm(wide2)
	defer release2()
	release1()
	select {
	case shown := <-done:
		if shown {
			t.Error("a memory slide was shown after the Immich server changed")
		}
	case <-started2:
		release2()
		<-done
		t.Error("the next memory slide was fetched after the Immich server changed")
	case <-time.After(3 * time.Second):
		t.Fatal("the look did not end")
	}
	f.mu.Lock()
	left := len(f.slideshow.memoriesQueue)
	f.mu.Unlock()
	if left != 0 {
		t.Errorf("%d memory slides of the server before left queued", left)
	}
}
