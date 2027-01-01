package home

import (
	"encoding/json"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
)

// fakeLibrary is an Immich server with a library, newest first, that searches as Immich does.
type fakeLibrary struct {
	taken    []time.Time // photo i's, newest first
	noRandom bool
	asked    int
	random   int
	filters  []map[string]any // every search's body
}

func fakeID(i int) string { return fmt.Sprintf("00000000-0000-4000-8000-%012d", i) }

func (l *fakeLibrary) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var q map[string]any
	_ = json.NewDecoder(r.Body).Decode(&q)
	l.asked++
	l.filters = append(l.filters, q)
	size := int(q["size"].(float64))
	item := func(i int) map[string]any {
		return map[string]any{"id": fakeID(i), "type": "IMAGE", "localDateTime": l.taken[i].UTC().Format(immichTime)}
	}
	items := []map[string]any{}
	switch {
	case r.URL.Path == "/api/search/random" && !l.noRandom:
		l.random++
		for _, i := range rand.Perm(len(l.taken))[:min(size, len(l.taken))] {
			items = append(items, item(i))
		}
		_ = json.NewEncoder(w).Encode(items)
	case r.URL.Path == "/api/search/metadata":
		after, _ := q["takenAfter"].(string)
		before, _ := q["takenBefore"].(string)
		var match []int
		for i, t := range l.taken {
			s := t.UTC().Format(immichTime)
			if (after == "" || s >= after) && (before == "" || s <= before) {
				match = append(match, i)
			}
		}
		page := int(q["page"].(float64))
		from := min((page-1)*size, len(match))
		to := min(from+size, len(match))
		for _, i := range match[from:to] {
			items = append(items, item(i))
		}
		var next any
		if to < len(match) {
			next = fmt.Sprint(page + 1)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"assets": map[string]any{"items": items, "nextPage": next}})
	default:
		http.NotFound(w, r)
	}
}

// useLibrary points the device at l, with room for only most photos in the slideshow's list.
func useLibrary(t *testing.T, l *fakeLibrary, most int, h config.Slideshow) config.Slideshow {
	t.Helper()
	letLoopback(t)
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	srv := httptest.NewServer(l)
	t.Cleanup(srv.Close)
	if err := config.Set().Home().Immich(config.Immich{Server: srv.URL, Key: testKey}); err != nil {
		t.Fatal(err)
	}
	was := slideshowPhotoCap
	slideshowPhotoCap = most
	t.Cleanup(func() { slideshowPhotoCap = was })
	h.Mode = config.SlideshowBackground
	return h
}

// yearsOf is a library of a photo a day for as many years, and none in the years named.
func yearsOf(years int, without ...int) []time.Time {
	var out []time.Time
	noon := time.Now()
	noon = time.Date(noon.Year(), noon.Month(), noon.Day(), 12, 0, 0, 0, time.UTC)
	for d := range years * 365 {
		if t := noon.AddDate(0, 0, -d); !slices.Contains(without, noon.Year()-t.Year()) {
			out = append(out, t)
		}
	}
	return out
}

// A library larger than the list shows this day from every year it has, and its old photos turn up in the
// rotation (#1285).
func TestLargeImmichLibraryReachesItsOldYears(t *testing.T) {
	l := &fakeLibrary{taken: yearsOf(12, 3, 4, 5)}
	h := useLibrary(t, l, 300, config.Slideshow{Source: ImmichAll, Memories: true})
	entries, _, err := gatherSlideshowFull(h)
	if err != nil {
		t.Fatal(err)
	}
	if l.random == 0 {
		t.Error("the server was not asked for photos at random")
	}
	if len(entries) < 200 || len(entries) > 450 {
		t.Errorf("%d photos, want about the 300 there is room for and the days", len(entries))
	}
	old := 0
	ids := map[string]bool{}
	for _, e := range entries {
		if ids[e.Media.ID] {
			t.Fatalf("%s is in the list twice", e.Media.ID)
		}
		ids[e.Media.ID] = true
		if e.Date.Year < time.Now().Year()-6 {
			old++
		}
	}
	if old < 60 {
		t.Errorf("%d photos are over six years old, want about half", old)
	}
	today := time.Now()
	got := map[int]bool{}
	for _, m := range selectMemories(entries, today) {
		got[m.YearsAgo] = true
	}
	for _, y := range []int{1, 2, 6, 7, 8, 9, 10, 11} {
		if !got[y] {
			t.Errorf("nothing from %d years ago among this day's photos: %v", y, got)
		}
	}
	if l.asked > 40 {
		t.Errorf("%d requests", l.asked)
	}
}

// The slideshow's own days hold for the earlier years too.
func TestImmichOnThisDayKeepsTheFilter(t *testing.T) {
	l := &fakeLibrary{taken: yearsOf(12)}
	first := time.Now().AddDate(-5, 0, -20).Format(config.PhotoDay)
	last := time.Now().AddDate(-2, 0, 20).Format(config.PhotoDay)
	h := useLibrary(t, l, 100, config.Slideshow{Source: ImmichAll, Memories: true, ImmichFavorites: true, ImmichFrom: first, ImmichTo: last})
	entries, _, err := gatherSlideshowFull(h)
	if err != nil {
		t.Fatal(err)
	}
	start, err := time.ParseInLocation(config.PhotoDay, first, time.Local)
	if err != nil {
		t.Fatal(err)
	}
	got := map[int]bool{}
	for _, m := range selectMemories(entries, time.Now()) {
		got[m.YearsAgo] = true
	}
	for y := 1; y < 12; y++ {
		// The fake's random search knows no filter, so only what was asked for by date counts here.
		if y >= 2 && y <= 5 && !got[y] {
			t.Errorf("nothing from %d years ago: %v", y, got)
		}
	}
	for _, q := range l.filters {
		if q["isFavorite"] != true || q["visibility"] != "timeline" || q["type"] != "IMAGE" {
			t.Fatalf("a search left the filter out: %v", q)
		}
		if a, b := q["takenAfter"].(string), q["takenBefore"].(string); a > b {
			t.Errorf("asked for photos after %s and before %s", a, b)
		}
		if a, _ := q["takenAfter"].(string); a < start.UTC().Format(immichTime) {
			t.Errorf("asked for photos from %s, before the first day %s", a, first)
		}
	}
}

// Without On this day, and for a library that fits, nothing more is asked than whether there is more.
func TestSmallImmichLibraryIsListedAsBefore(t *testing.T) {
	l := &fakeLibrary{taken: yearsOf(1)}
	h := useLibrary(t, l, 1000, config.Slideshow{Source: ImmichAll, Memories: true})
	entries, _, err := gatherSlideshowFull(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != len(l.taken) || l.random != 0 || l.asked != 2 {
		t.Errorf("%d of %d photos in %d requests (%d at random), want all in 2 (0)", len(entries), len(l.taken), l.asked, l.random)
	}
}

// A server with no random search still gives the newest photos, and this day's from every year.
func TestLargeImmichLibraryWithoutRandomSearch(t *testing.T) {
	l := &fakeLibrary{taken: yearsOf(8), noRandom: true}
	h := useLibrary(t, l, 200, config.Slideshow{Source: ImmichAll, Memories: true})
	entries, _, err := gatherSlideshowFull(h)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) < 200 {
		t.Errorf("%d photos, want the 200 there is room for", len(entries))
	}
	years := map[int]bool{}
	for _, m := range selectMemories(entries, time.Now()) {
		years[m.YearsAgo] = true
	}
	if len(years) != 7 {
		t.Errorf("this day from the years %v, want all seven", years)
	}
}

// The days around the turn of the year and a leap day find every year, past years with nothing in them.
func TestImmichOnThisDayAtTheEdges(t *testing.T) {
	for _, day := range []string{"2026-01-01", "2026-01-03", "2025-12-31", "2025-12-29", "2028-02-29", "2027-02-28", "2027-03-01"} {
		today, err := time.ParseInLocation(config.PhotoDay, day, time.Local)
		if err != nil {
			t.Fatal(err)
		}
		today = today.Add(9 * time.Hour)
		l := &fakeLibrary{}
		for d := range 14 * 366 {
			at := time.Date(today.Year(), today.Month(), today.Day()-d, 12, 0, 0, 0, time.UTC)
			if ago := d / 365; ago != 4 && ago != 5 && ago != 6 {
				l.taken = append(l.taken, at)
			}
		}
		useLibrary(t, l, 100, config.Slideshow{Source: ImmichAll})
		photos, dates, err := immichOnThisDay(t.Context(), config.Get().Home.Immich, map[string]any{"type": "IMAGE"}, today)
		if err != nil {
			t.Fatal(err)
		}
		var entries []slideshowEntry
		for _, p := range photos {
			entries = append(entries, slideshowEntry{Media: p, Date: dates[p.ID]})
		}
		got := map[int]bool{}
		for _, m := range selectMemories(entries, today) {
			got[m.YearsAgo] = true
		}
		for _, y := range []int{1, 2, 3, 8, 9, 10, 11, 12} {
			if !got[y] {
				t.Errorf("%s: nothing from %d years ago: %v", day, y, got)
			}
		}
		if l.asked > 30 {
			t.Errorf("%s: %d requests", day, l.asked)
		}
	}
}

// A holiday with thousands of photos around the day keeps the ones nearest it, and the years before it.
func TestImmichOnThisDayKeepsTheNearestOfMany(t *testing.T) {
	today := time.Date(2026, 7, 14, 9, 0, 0, 0, time.Local)
	l := &fakeLibrary{}
	for y := 1; y <= 10; y++ {
		for d := 4; d >= -4; d-- {
			for i := range 200 {
				l.taken = append(l.taken, time.Date(2026-y, 7, 14+d, 20, 59-i/4, 0, 0, time.UTC))
			}
		}
	}
	useLibrary(t, l, 100, config.Slideshow{Source: ImmichAll})
	photos, dates, err := immichOnThisDay(t.Context(), config.Get().Home.Immich, map[string]any{"type": "IMAGE"}, today)
	if err != nil {
		t.Fatal(err)
	}
	if len(photos) != 10*immichYearMost {
		t.Errorf("%d photos, want %d from each of ten years", len(photos), immichYearMost)
	}
	years := map[int]int{}
	for _, p := range photos {
		if d := dates[p.ID]; d.Month == 7 && d.Day == 14 {
			years[d.Year]++
		}
	}
	for y := 2016; y <= 2025; y++ {
		if years[y] != immichYearMost {
			t.Errorf("%d: %d photos of the day itself, want %d", y, years[y], immichYearMost)
		}
	}
}
