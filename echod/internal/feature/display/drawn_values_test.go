//go:build !dot && !spot

package display

import (
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// A tile's value goes on two lines only when asked to and when it does not fit on one: broken where its
// parts meet, else between words, and cut short only at the end of the second.
func TestTileValueWrapsBeforeItClips(t *testing.T) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	face := r.textFace(false, 21)

	if got := r.tileValue(face, "On · 60%", r.width(face, "On · 60%"), true); len(got) != 1 || got[0] != "On · 60%" {
		t.Errorf("a value that fits: %q", got)
	}
	long := "20° · Auto to 15°"
	room := r.width(face, "Auto to 15°") + 2
	if got := r.tileValue(face, long, room, false); len(got) != 1 || got[0] != long {
		t.Errorf("a value not asked onto two lines: %q, want it whole, to be cut where it is drawn", got)
	}
	if got := r.tileValue(face, long, room, true); len(got) != 2 || got[0] != "20°" || got[1] != "Auto to 15°" {
		t.Errorf("a thermostat's value on two lines: %q, want 20° and Auto to 15°", got)
	}

	words := "Harbor Glass Quartet and Mira Vale"
	narrow := r.width(face, "Harbor Glass Quartet") + 2
	if got := r.tileValue(face, words, narrow, true); len(got) != 2 || got[0] != "Harbor Glass Quartet" || got[1] != "and Mira Vale" {
		t.Errorf("a value with no parts on two lines: %q", got)
	}
	much := strings.Repeat("Boost 42m to 22° ", 4)
	got := r.tileValue(face, much, narrow, true)
	if len(got) != 2 || !strings.HasSuffix(got[1], "…") {
		t.Errorf("a value too long for two lines: %q, want two, the second ending in an ellipsis", got)
	}
	for _, l := range got {
		if w := r.width(face, l); w > narrow {
			t.Errorf("line %q is %d wide, room is %d", l, w, narrow)
		}
	}

	// A word too wide for a line is cut on its line, never drawn past the tile ([review] on 520fd0529).
	digits := "123456789012345 kWh"
	tight := r.width(face, "1234567890") + 2
	got = r.tileValue(face, digits, tight, true)
	if len(got) != 2 {
		t.Errorf("a value with a word too wide for its line: %q, want two lines", got)
	}
	for _, l := range got {
		if w := r.width(face, l); w > tight {
			t.Errorf("%q: line %q is %d wide, room is %d", digits, l, w, tight)
		}
	}
	if got := r.tileValue(face, "123456789012345678901234", tight, true); len(got) != 1 || r.width(face, got[0]) > tight {
		t.Errorf("one word too wide for the tile: %q, want it on one line cut to %d", got, tight)
	}

	// Where its parts meet is where it breaks only when the second part fits too; otherwise between
	// words when that fits on two, so the target is not cut off ([review] on 520fd0529).
	boost := "21° · Boost 42m to 23°"
	mid := r.width(face, "21° · Boost") + 2
	if r.width(face, "Boost 42m to 23°") <= mid {
		t.Fatalf("test setup: the second part fits in %d", mid)
	}
	if got := r.tileValue(face, boost, mid, true); len(got) != 2 || got[0] != "21° · Boost" || got[1] != "42m to 23°" {
		t.Errorf("%q in %d: %q, want 21° · Boost and 42m to 23°", boost, mid, got)
	}

	// A wrap that would cut the value short does not win over the break where its parts meet.
	super := "20° · Supercalifragilisticexpialidocious"
	if got := r.tileValue(face, super, mid, true); len(got) != 2 || got[0] != "20°" || !strings.HasPrefix(got[1], "Super") {
		t.Errorf("%q in %d: %q, want 20° and the rest cut short", super, mid, got)
	}
}

// A thermostat's value too long for its line, on a tile filling the screen, is drawn on two lines
// with the name moved up for them, all of it above the tile's track, whether the name takes one line
// or two, and on a page of nine tiles too; on a tile of the usual size the words stay where they were.
// With SHOW_PREVIEW set, the pages are written there to look at.
func TestATallTileShowsItsValueOnTwoLines(t *testing.T) {
	for _, c := range []struct {
		name  string
		tiles int
	}{{"Heating", 3}, {"Garden studio heating", 3}, {"Heating", 9}} {
		t.Run(fmt.Sprintf("%s, %d tiles", c.name, c.tiles), func(t *testing.T) { tallTileValue(t, c.name, c.tiles) })
	}
}

func tallTileValue(t *testing.T, name string, count int) {
	at := time.Date(2026, 12, 15, 21, 7, 0, 0, time.Local)
	heating := func(value string) dashboard.Tile {
		return dashboard.Tile{Entity: "climate.annex", Name: name, Icon: "thermostat", Value: value,
			Adjust: &dashboard.Adjust{Entity: "climate.annex", Kind: "temperature", Value: 15, Min: 5, Max: 30, Step: 0.5}}
	}
	long, short := heating("20° · Auto to 15°"), heating("20°")
	view := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{{Tiles: []dashboard.Tile{
		{Name: "Back", Icon: "arrow-left", Tap: &dashboard.Action{View: "home"}},
		{Name: "Desk lamp", Icon: "power-plug", Value: "On", On: true,
			Tap: &dashboard.Action{Entity: "switch.annex_desk", Service: "switch.toggle"}},
		long,
	}}}}}}
	for i := 3; i < count; i++ {
		view.Sections[0].Blocks[0].Tiles = append(view.Sections[0].Blocks[0].Tiles,
			dashboard.Tile{Name: fmt.Sprintf("Room %d", i), Icon: "thermostat", Value: "18°"})
	}

	for _, size := range []string{"fill", ""} {
		img := image.NewRGBA(image.Rect(0, 0, showWide, showHigh))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: view, dashTiles: size})
		zones, _ := r.dash()
		if len(zones) < 3 {
			t.Fatalf("%q: %d tiles to tap, want at least 3", size, len(zones))
		}
		box := zones[2].r
		pal := r.palette(view.Theme)

		// The rows a tile's words take: the tile drawn with them, against it drawn without.
		words := func(tile dashboard.Tile) (top, bottom int) {
			blank := tile
			blank.Name, blank.Value = "", ""
			with, without := image.NewRGBA(img.Bounds()), image.NewRGBA(img.Bounds())
			r.dst = with
			r.tileSized(box, tile, pal, dashAdjusting{}, false)
			r.dst = without
			r.tileSized(box, blank, pal, dashAdjusting{}, false)
			r.dst = img
			top, bottom = box.Max.Y, box.Min.Y
			for y := box.Min.Y; y < box.Max.Y; y++ {
				for x := box.Min.X; x < box.Max.X; x++ {
					if with.RGBAAt(x, y) != without.RGBAAt(x, y) {
						top, bottom = min(top, y), max(bottom, y)
					}
				}
			}
			return top, bottom
		}
		longTop, longBottom := words(long)
		shortTop, _ := words(short)

		k, _ := r.tileScale(box)
		if size == "fill" {
			if longTop >= shortTop-r.s(int(10*k)) {
				t.Errorf("fill: the name is not moved up for a value on two lines: words start at %d, with a short value %d", longTop, shortTop)
			}
			if track := box.Max.Y - r.s(int(9*k)); longBottom >= track {
				t.Errorf("fill: the words reach %d, into the track at %d", longBottom, track)
			}
		} else if longTop != shortTop {
			t.Errorf("a tile of the usual size moved its words for a long value: %d, with a short one %d", longTop, shortTop)
		}

		if dir := os.Getenv("SHOW_PREVIEW"); dir != "" {
			file := fmt.Sprintf("dash-value-%s-%s-%d.png", map[string]string{"": "normal", "fill": "fill"}[size], strings.ReplaceAll(name, " ", "-"), count)
			f, err := os.Create(filepath.Join(dir, file))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
}
