//go:build !dot && !spot

package display

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/jpeg"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
	"github.com/HuskerMinion/techo5/echod/internal/feature/tessera"
)

// A player's tile bigger than one cell draws the cover of what it plays, filling the tile and darkened
// under its words, once it has come, fetched once for each picture; a tile of one cell, and a player
// that is off, fetch none. Until the cover comes the tile is drawn as any other.
func TestTesseraPlayerTileShowsItsCover(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	red := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for i := 0; i < len(red.Pix); i += 4 {
		red.Pix[i], red.Pix[i+3] = 230, 255
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, red, nil); err != nil {
		t.Fatal(err)
	}
	was := fetchTessCover
	asked := make(chan string, 8)
	fetchTessCover = func(_ context.Context, entity string) ([]byte, error) {
		asked <- entity
		return jpg.Bytes(), nil
	}
	came := make(chan struct{}, 8)
	tessCovers.mu.Lock()
	wasWake := tessCovers.wake
	tessCovers.wake = func() { came <- struct{}{} }
	tessCovers.covers = map[tessCoverKey]*tessCover{}
	tessCovers.mu.Unlock()
	t.Cleanup(func() {
		fetchTessCover = was
		tessCovers.mu.Lock()
		tessCovers.wake, tessCovers.covers = wasWake, map[tessCoverKey]*tessCover{}
		tessCovers.mu.Unlock()
	})

	slot := func(n int) *int { return &n }
	layout := func(mark string) *tessera.Layout {
		return &tessera.Layout{
			Rev:   "cover0123456789a",
			Begin: tessera.Begin{Pages: 1, Tiles: 3, Home: 0},
			Pages: []tessera.Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
			Tiles: []tessera.Tile{
				{I: 0, Slot: slot(0), Entity: "media_player.kitchen", Name: "Kitchen", State: "paused",
					A: json.RawMessage(`{"media_title":"Song"}`), O: json.RawMessage(`{"size":"square"}`), X: json.RawMessage(`{"artist":"Band","pic":"` + mark + `"}`)},
				{I: 1, Slot: slot(2), Entity: "media_player.hall", Name: "Hall", State: "playing",
					A: json.RawMessage(`{"media_title":"Song"}`), O: json.RawMessage(`{}`), X: json.RawMessage(`{"pic":"0123456789"}`)},
				{I: 2, Slot: slot(6), Entity: "media_player.off", Name: "Off", State: "off",
					A: json.RawMessage(`{}`), O: json.RawMessage(`{"size":"wide"}`), X: json.RawMessage(`{"pic":"0123456789"}`)},
			},
		}
	}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	frame := func(mark string) scene {
		return scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera,
			tessera: tessera.Place(layout(mark), 4, 3), tessOn: true}
	}
	r.draw(frame("aaaaaaaaaa"))
	var box image.Rectangle
	zones, _ := r.dash()
	for _, z := range zones {
		if z.entity == "media_player.kitchen" {
			box = z.r
		}
	}
	if box.Empty() {
		t.Fatal("the player's tile is not drawn")
	}
	isCover := func() bool {
		c := r.dst.RGBAAt(box.Min.X+box.Dx()/2, box.Min.Y+box.Dy()/3)
		return c.R > 110 && c.G < 50 && c.B < 50
	}
	if isCover() {
		t.Fatal("a cover drawn before one came")
	}
	wait := func() {
		t.Helper()
		select {
		case e := <-asked:
			if e != "media_player.kitchen" {
				t.Fatalf("asked for %q's cover", e)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("no cover asked for")
		}
		select {
		case <-came:
		case <-time.After(5 * time.Second):
			t.Fatal("the cover never woke the screen")
		}
	}
	wait()
	r.draw(frame("aaaaaaaaaa"))
	if !isCover() {
		t.Fatalf("the tile is %v, not the cover's red", r.dst.RGBAAt(box.Min.X+box.Dx()/2, box.Min.Y+box.Dy()/3))
	}
	// Drawn again, the same cover is not fetched again; another picture is.
	r.draw(frame("aaaaaaaaaa"))
	select {
	case e := <-asked:
		t.Fatalf("the same cover of %q fetched again", e)
	case <-time.After(50 * time.Millisecond):
	}
	r.draw(frame("bbbbbbbbbb"))
	wait()
	select {
	case e := <-asked:
		t.Fatalf("a cover of %q fetched that no tile shows", e)
	case <-time.After(50 * time.Millisecond):
	}
}

// The same media player placed on two differently sized tiles on one page must cache both sizes
// independently so drawing further frames starts no new fetches or wakes.
func TestTesseraPlayerTwoSizesDoNotRefetch(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	red := image.NewRGBA(image.Rect(0, 0, 300, 300))
	for i := 0; i < len(red.Pix); i += 4 {
		red.Pix[i], red.Pix[i+3] = 230, 255
	}
	var jpg bytes.Buffer
	if err := jpeg.Encode(&jpg, red, nil); err != nil {
		t.Fatal(err)
	}
	was := fetchTessCover
	asked := make(chan string, 16)
	fetchTessCover = func(_ context.Context, entity string) ([]byte, error) {
		asked <- entity
		return jpg.Bytes(), nil
	}
	came := make(chan struct{}, 16)
	tessCovers.mu.Lock()
	wasWake := tessCovers.wake
	tessCovers.wake = func() { came <- struct{}{} }
	tessCovers.covers = map[tessCoverKey]*tessCover{}
	tessCovers.mu.Unlock()
	t.Cleanup(func() {
		fetchTessCover = was
		tessCovers.mu.Lock()
		tessCovers.wake, tessCovers.covers = wasWake, map[tessCoverKey]*tessCover{}
		tessCovers.mu.Unlock()
	})

	slot := func(n int) *int { return &n }
	layout := &tessera.Layout{
		Rev:   "cover2sizes01234",
		Begin: tessera.Begin{Pages: 1, Tiles: 2, Home: 0},
		Pages: []tessera.Page{{P: 0, Title: "Home", Items: json.RawMessage(`[]`)}},
		Tiles: []tessera.Tile{
			{I: 0, Slot: slot(0), Entity: "media_player.kitchen", Name: "Kitchen Square", State: "playing",
				A: json.RawMessage(`{"media_title":"Song"}`), O: json.RawMessage(`{"size":"square"}`), X: json.RawMessage(`{"artist":"Band","pic":"aaaaaaaaaa"}`)},
			{I: 1, Slot: slot(2), Entity: "media_player.kitchen", Name: "Kitchen Wide", State: "playing",
				A: json.RawMessage(`{"media_title":"Song"}`), O: json.RawMessage(`{"size":"wide"}`), X: json.RawMessage(`{"artist":"Band","pic":"aaaaaaaaaa"}`)},
		},
	}
	placed := tessera.Place(layout, 4, 3)
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	frame := func() scene {
		return scene{now: time.Now(), phase: "idle", showDash: true, dashMode: config.DashboardTessera,
			tessera: placed, tessOn: true}
	}

	r.draw(frame())
	var boxes []image.Rectangle
	zones, _ := r.dash()
	for _, z := range zones {
		if z.entity == "media_player.kitchen" {
			boxes = append(boxes, z.r)
		}
	}
	if len(boxes) != 2 {
		t.Fatalf("got %d player tiles, want 2", len(boxes))
	}
	if boxes[0].Size() == boxes[1].Size() {
		t.Fatalf("expected two distinct tile sizes, both were %v", boxes[0].Size())
	}

	for i := range 2 {
		select {
		case e := <-asked:
			if e != "media_player.kitchen" {
				t.Fatalf("fetch %d asked for %q", i, e)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for fetch %d", i)
		}
		select {
		case <-came:
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for wake %d", i)
		}
	}

	r.draw(frame())
	for i, box := range boxes {
		c := r.dst.RGBAAt(box.Min.X+box.Dx()/2, box.Min.Y+box.Dy()/3)
		if !(c.R > 110 && c.G < 50 && c.B < 50) {
			t.Fatalf("tile %d (%v) pixel is %v, expected red cover", i, box.Size(), c)
		}
	}

	for range 5 {
		r.draw(frame())
	}
	select {
	case e := <-asked:
		t.Fatalf("unexpected refetch of %q after both tile sizes arrived", e)
	case <-came:
		t.Fatal("unexpected wake after both tile sizes arrived")
	case <-time.After(50 * time.Millisecond):
	}
}

// A cover asking to be sure says Open on its button, a lock Unlock (#1031).
func TestTheConfirmButtonSaysWhatTheSecondTapDoes(t *testing.T) {
	if got := confirmLabel("cover.garage"); got != "Open" {
		t.Errorf("cover: %q", got)
	}
	if got := confirmLabel("lock.front"); got != "Unlock" {
		t.Errorf("lock: %q", got)
	}
}

// The name beside the button keeps the room the button leaves it: on a cover, the width of Open, not
// of the longer Unlock. A two-column guarded garage on a Show 8 in German reads "Garage", not "Gar…"
// (#1031).
func TestTheNameBesideTheConfirmButtonGetsTheRoomItLeaves(t *testing.T) {
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })
	if err := config.Set().Screen().Language("de"); err != nil {
		t.Fatal(err)
	}
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, show8Wide, show8High)))
	pal := r.palette(dashboard.Theme{})
	// A tile of a 6×5 grid on the Show 8, two columns wide and one row high, measured as the page does.
	gap := r.s(dashGap)
	area := image.Rect(r.s(dashSide), r.s(tessBarH), r.w-r.s(dashSide), r.h-r.s(dashSide))
	cw, ch := (area.Dx()-5*gap)/6, (area.Dy()-4*gap)/5
	b := image.Rect(0, 0, 2*cw+gap, ch)
	name := func(entity string) image.Rectangle {
		r.over.record, r.over.boxes, r.over.tall = true, nil, nil
		defer func() { r.over.record = false }()
		r.tessTile(b, tessera.Placed{Entity: entity, Name: "Garage", Value: "Zu", Icon: "garage", Confirm: true, Cols: 2, Rows: 1}, pal, dashAdjusting{}, time.Now())
		// The name is the upper of the two lines beside the badge; the badge's icon is noted too, left of them.
		var top image.Rectangle
		for _, box := range r.over.boxes {
			if box.Min.X > b.Min.X+b.Dx()/8 && box.Min.X < b.Min.X+b.Dx()/2 && (top.Empty() || box.Min.Y < top.Min.Y) {
				top = box
			}
		}
		return top
	}
	cover, lock := name("cover.garage"), name("lock.garage")
	if cover.Empty() || lock.Empty() {
		t.Fatalf("no name noted: cover %v, lock %v", cover, lock)
	}
	if cover.Dx() <= lock.Dx() {
		t.Errorf("the cover's name is %d wide, the lock's %d: the cover's should get the room Öffnen leaves", cover.Dx(), lock.Dx())
	}
}
