//go:build !dot && !spot

package display

import (
	"image"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/vapick"
)

// Every row of the picker and its × are where a finger lands on them, at the Show 5's size and the
// Show 8's: what is drawn and what a tap means come from the same rectangles.
func TestThePickerIsTappedWhereItIsDrawn(t *testing.T) {
	for _, size := range []image.Point{{960, 480}, {1280, 800}} {
		img := image.NewRGBA(image.Rect(0, 0, size.X, size.Y))
		r := newRenderer(img)
		s := scene{showPick: true, pick: vapick.State{Showing: true, Query: "dune", Items: []vapick.Item{
			{Kind: "movie", Title: "Dune", Year: "2021"},
			{Kind: "movie", Title: "Dune: Parte dos", Year: "2024"},
			{Kind: "show", Title: "Dune: Prophecy"},
		}}}
		r.pickPage(s)

		for i := range s.pick.Items {
			row := r.pickZones[i].r
			if row.Max.Y > r.h-r.s(pickFoot) {
				t.Errorf("%v: row %d runs into the counter's line at %v", size, i, row)
			}
			if _, got := r.pickTapped(row.Min.X+row.Dx()/2, row.Min.Y+row.Dy()/2); got != i {
				t.Errorf("%v: row %d reads as row %d", size, i, got)
			}
		}
		if closeBtn, row := r.pickTapped(r.pickCloseAt.Min.X+r.pickCloseAt.Dx()/2, r.pickCloseAt.Min.Y+r.pickCloseAt.Dy()/2); !closeBtn || row != -1 {
			t.Errorf("%v: the × reads as close=%v row=%d", size, closeBtn, row)
		}
		// Above the first row is the title's line, which is no row.
		if closeBtn, row := r.pickTapped(size.X/2, r.s(pickTop)-r.s(30)); closeBtn || row != -1 {
			t.Errorf("%v: the title reads as close=%v row=%d", size, closeBtn, row)
		}
	}
}

// With PICK_PREVIEW set to a folder, and a live Video Assistant in VA_URL and
// VA_TOKEN, the picker page is written there on the Show 5 and the Show 8 as
// the server answers right now: the real search for PICK_QUERY (dune unless
// said otherwise), the real posters, the real everything. It is a preview, not
// a test of the server: unreachable, it says so and passes.
func TestPickerPreview(t *testing.T) {
	dir, url, token := os.Getenv("PICK_PREVIEW"), os.Getenv("VA_URL"), os.Getenv("VA_TOKEN")
	if dir == "" {
		t.Skip("PICK_PREVIEW not set")
	}
	if _, err := http.Get(url + "/api/health"); err != nil {
		t.Skipf("the Video Assistant at %s is not answering: %v", url, err)
	}
	config.Use(filepath.Join(t.TempDir(), "state.json"))
	if err := config.Set().Video().On(true); err != nil {
		t.Fatal(err)
	}
	if err := config.Set().VideoPick().Set(true, url, token, 3); err != nil {
		t.Fatal(err)
	}
	q := os.Getenv("PICK_QUERY")
	if q == "" {
		q = "dune"
	}
	if _, err := vapick.Get().Show(q); err != nil {
		t.Fatalf("the search failed: %v", err)
	}
	defer vapick.Get().Close()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		st := vapick.Get().State()
		waiting := false
		for _, it := range st.Items {
			if it.Thumb != "" && it.Poster == nil {
				waiting = true
			}
		}
		if !waiting {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	for _, panel := range showPanels()[:2] {
		s := scene{showPick: true, pick: vapick.Get().State(),
			now: time.Date(2026, 11, 28, 19, 10, 0, 0, time.UTC), phase: "idle"}
		img := image.NewRGBA(image.Rect(0, 0, panel.wide, panel.high))
		newRenderer(img).draw(s)
		writePNG(t, dir, "picker-"+panel.name+".png", img)
	}
}
