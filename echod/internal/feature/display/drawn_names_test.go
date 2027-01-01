//go:build !dot && !spot

package display

import (
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// A tile's name is drawn at the usual size when it fits; when it does not, smaller on one line, then on
// two, and cut short only at the end of the second.
func TestTileNameWrapsBeforeItClips(t *testing.T) {
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	usual, small := r.textFace(false, 29), r.textFace(false, 21)
	smaller := func() font.Face { return small }

	lines, face := r.tileName(usual, smaller, "Porch", r.width(usual, "Porch"), false)
	if len(lines) != 1 || lines[0] != "Porch" || face != usual {
		t.Errorf("a name that fits: %q at the usual size %v", lines, face == usual)
	}

	long := "Kitchen island pendant lights"
	lines, face = r.tileName(usual, smaller, long, r.width(small, long), false)
	if len(lines) != 1 || lines[0] != long || face != small {
		t.Errorf("a name that fits smaller: %q, smaller %v", lines, face == small)
	}

	room := r.width(small, "Kitchen island pendant") + 2
	lines, face = r.tileName(usual, smaller, long, room, false)
	if len(lines) != 2 || lines[0] != "Kitchen island pendant" || lines[1] != "lights" || face != small {
		t.Errorf("a name on two lines: %q, smaller %v", lines, face == small)
	}

	words := strings.Repeat("Hallway ceiling light ", 4)
	lines, _ = r.tileName(usual, smaller, words, room, false)
	if len(lines) != 2 || !strings.HasSuffix(lines[1], "…") {
		t.Errorf("a name too long for two lines: %q, want two, the second ending in an ellipsis", lines)
	}
	for _, l := range lines {
		if w := r.width(small, l); w > room {
			t.Errorf("line %q is %d wide, room is %d", l, w, room)
		}
	}

	if lines, _ = r.tileName(usual, smaller, "", room, false); len(lines) != 1 || lines[0] != "" {
		t.Errorf("no name: %q", lines)
	}

	// A Japanese word too long for a line is split by the line, and the pieces stay one word: no space
	// is put in it, whether the name is that word alone or has others before it.
	for _, name := range []string{strings.Repeat("あ", 60), "Hall " + strings.Repeat("あ", 60)} {
		lines, _ = r.tileName(usual, smaller, name, room, false)
		if len(lines) != 2 {
			t.Errorf("%q: %d lines, want 2", name, len(lines))
			continue
		}
		if strings.Contains(lines[1], " ") || strings.Contains(lines[0], " ") && !strings.HasPrefix(name, lines[0]) {
			t.Errorf("%q drawn as %q: a space where there was none", name, lines)
		}
	}

	// The smaller face is not made for a name that fits.
	asked := false
	r.tileName(usual, func() font.Face { asked = true; return small }, "Porch", r.width(usual, "Porch"), false)
	if asked {
		t.Error("the smaller face was made for a name that fits")
	}
}

// Long names change how a tile's words are drawn and nothing else: its height is the usual one, and
// it is still a tap. With SHOW_PREVIEW set, each size is written there to look at.
func TestDashboardLongTileNames(t *testing.T) {
	dir := os.Getenv("SHOW_PREVIEW")
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	tile := func(name, value string) dashboard.Tile {
		return dashboard.Tile{Name: name, Icon: "lightbulb", Value: value, On: true,
			Tap: &dashboard.Action{Entity: "light.x", Service: "light.toggle"}}
	}
	view := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Heading: "Names"},
		{Tiles: []dashboard.Tile{
			tile("Ceiling", "On · 80%"),
			tile("Kitchen island pendant lights", "On"),
			tile("Master bedroom ensuite extractor fan boost", "Off"),
			tile("Understairs cupboard motion sensor battery", ""),
		}},
	}}}}
	for _, size := range []string{"", "large", "fill"} {
		img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
		r := newRenderer(img)
		r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: view, dashTiles: size})
		tiles, _ := r.dash()
		if len(tiles) != 4 {
			t.Fatalf("%q: %d tiles to tap, want 4", size, len(tiles))
		}
		for i, z := range tiles {
			if z.r.Dy() != tiles[0].r.Dy() {
				t.Errorf("%q: tile %d is %d tall, the first %d", size, i, z.r.Dy(), tiles[0].r.Dy())
			}
		}
		if dir != "" {
			name := "dash-names-" + map[string]string{"": "normal", "large": "large", "fill": "fill"}[size] + ".png"
			f, err := os.Create(filepath.Join(dir, name))
			if err != nil {
				t.Fatal(err)
			}
			png.Encode(f, img)
			f.Close()
		}
	}
}

// Tiles side by side draw their names at one size: when one name in a line does not fit at the usual
// size, the others in that line take the smaller face too, and a line whose names all fit keeps the
// usual size (#789). With SHOW_PREVIEW set, the page is written there to look at.
func TestDashboardTileLineSharesNameSize(t *testing.T) {
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	tile := func(name, value string) dashboard.Tile {
		return dashboard.Tile{Name: name, Icon: "lightbulb", Value: value, On: true,
			Tap: &dashboard.Action{Entity: "light.x", Service: "light.toggle"}}
	}
	view := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Heading: "Names"},
		{Tiles: []dashboard.Tile{
			tile("Fridge", "4.0 °C"),
			tile("Dehumidifier tank", "Full"),
			tile("Aircon", "Cool"),
			tile("Lamp", "On"),
			tile("Porch", "Off"),
		}},
	}}}}
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	r := newRenderer(img)
	r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: view, dashTiles: ""})
	zones, _ := r.dash()
	if len(zones) != 5 {
		t.Fatalf("%d tiles to tap, want 5", len(zones))
	}
	if zones[0].r.Min.Y != zones[1].r.Min.Y || zones[2].r.Min.Y == zones[0].r.Min.Y {
		t.Fatalf("not two to a line: %v %v %v", zones[0].r, zones[1].r, zones[2].r)
	}
	if !r.tileNameFits(zones[0].r, view.Sections[0].Blocks[1].Tiles[0]) || r.tileNameFits(zones[1].r, view.Sections[0].Blocks[1].Tiles[1]) {
		t.Fatal("the test's names do not fit and miss as they should")
	}

	// Each tile as drawn on the page, against the same tile drawn over it in the smaller face or the
	// usual one.
	pal := r.palette(view.Theme)
	drawn := func(i int, small bool) bool {
		box := zones[i].r
		alone := image.NewRGBA(img.Bounds())
		copy(alone.Pix, img.Pix)
		r.dst = alone
		r.tileSized(box, view.Sections[0].Blocks[1].Tiles[i], pal, dashAdjusting{}, small)
		r.dst = img
		// Inside the rounded corners, which blend over themselves when drawn twice.
		box = box.Inset(int(pal.rad) + 1)
		for y := box.Min.Y; y < box.Max.Y; y++ {
			for x := box.Min.X; x < box.Max.X; x++ {
				if img.RGBAAt(x, y) != alone.RGBAAt(x, y) {
					return false
				}
			}
		}
		return true
	}
	if !drawn(0, true) || drawn(0, false) {
		t.Error("the short name beside a long one is not drawn in the smaller face")
	}
	if !drawn(2, false) || !drawn(3, false) || !drawn(4, false) {
		t.Error("a line whose names all fit, or a tile alone in its line, is not drawn at the usual size")
	}

	if dir := os.Getenv("SHOW_PREVIEW"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "dash-names-line-show8.png"))
		if err != nil {
			t.Fatal(err)
		}
		png.Encode(f, img)
		f.Close()
	}
}
