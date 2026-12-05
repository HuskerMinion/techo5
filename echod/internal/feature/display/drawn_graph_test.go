//go:build !dot && !spot

package display

import (
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// Graph cards keep graphH for the default two rows or fewer, grow by half a graphH plus the card
// gap for each row past two, and clamp to the visible panel height.
func TestGraphHeightHonorsRows(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	r := newRenderer(img)
	pal := r.palette(dashboard.Theme{})

	one := r.s(graphH)
	gap := r.s(dashGap)
	step := one/2 + gap
	limit := r.h - 2*r.s(dashSide)
	cases := []struct {
		high int
		want int
	}{
		{0, one},
		{1, one},
		{2, one},
		{3, one + step},
		{4, one + 2*step},
		{9, limit},
	}
	pts := []float64{68, 70, 72, 71, 73}
	for _, tc := range cases {
		if got := r.graphHeight(tc.high); got != tc.want {
			t.Errorf("graphHeight(%d) = %d, want %d", tc.high, got, tc.want)
		}
		var zones []dashTile
		got := r.block(dashboard.Block{Graph: &dashboard.Graph{Name: "Temp", Value: "72°", Points: pts, High: tc.high}},
			0, 0, r.s(400), pal, dashAdjusting{}, &zones)
		if got != tc.want {
			t.Errorf("block height for High=%d is %d, want %d", tc.high, got, tc.want)
		}
	}
}

// Graph cards draw their line in the card's or entity's color when given, and fall back to the
// theme's accent when zero. With SHOW_PREVIEW set, a four-row colored graph beside two stacked
// default graphs is written there for the golden previews.
func TestGraphLineColorAndPreview(t *testing.T) {
	teal := color.RGBA{0x00, 0x96, 0x88, 255}
	blue := color.RGBA{0x21, 0x96, 0xf3, 255}
	tempPts := []float64{
		67.2, 67.0, 66.8, 66.9, 67.4, 68.1, 69.0, 70.2, 71.1, 71.8, 72.4, 72.6,
		72.3, 71.9, 71.5, 71.2, 70.8, 70.6, 70.9, 71.4, 71.8, 72.1, 72.0, 71.6,
	}
	humidPts := []float64{
		54, 53, 52, 51, 50, 49, 48, 47, 46, 45, 45, 46,
		47, 48, 49, 50, 49, 48, 47, 46, 46, 47, 48, 48,
	}
	powerPts := []float64{
		320, 310, 305, 315, 480, 620, 540, 410, 390, 430, 510, 590,
		640, 580, 470, 420, 450, 520, 680, 740, 690, 560, 440, 380,
	}
	view := dashboard.Drawn{
		Sections: []dashboard.Section{
			{Blocks: []dashboard.Block{
				{Heading: "Climate"},
				{Graph: &dashboard.Graph{
					Name: "Living room", Icon: "thermometer", Value: "71.6°F",
					Points: tempPts, Color: teal, High: 4,
				}},
			}},
			{Blocks: []dashboard.Block{
				{Heading: "History"},
				{Graph: &dashboard.Graph{
					Name: "Humidity", Icon: "water-percent", Value: "48%",
					Points: humidPts, Color: blue,
				}},
				{Graph: &dashboard.Graph{
					Name: "House power", Icon: "flash", Value: "380 W",
					Points: powerPts,
				}},
			}},
		},
	}

	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	img := image.NewRGBA(image.Rect(0, 0, show8Wide, show8High))
	r := newRenderer(img)
	r.draw(scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: view})

	countColor := func(box image.Rectangle, want color.RGBA) int {
		n := 0
		for y := box.Min.Y; y < box.Max.Y; y++ {
			for x := box.Min.X; x < box.Max.X; x++ {
				if img.RGBAAt(x, y) == want {
					n++
				}
			}
		}
		return n
	}

	left := image.Rect(0, 0, show8Wide/2, show8High)
	rightTop := image.Rect(show8Wide/2, 0, show8Wide, show8High/2)
	rightBot := image.Rect(show8Wide/2, show8High/2, show8Wide, show8High)

	if n := countColor(left, teal); n < 50 {
		t.Errorf("left four-row teal graph has only %d teal pixels, want a drawn line", n)
	}
	if n := countColor(left, amber); n != 0 {
		t.Errorf("left four-row teal graph drew %d accent pixels, want none", n)
	}
	if n := countColor(rightTop, blue); n < 50 {
		t.Errorf("top-right blue history graph has only %d blue pixels, want a drawn line", n)
	}
	if n := countColor(rightBot, amber); n < 50 {
		t.Errorf("bottom-right default graph has only %d accent pixels, want fallback accent line", n)
	}

	if dir := os.Getenv("SHOW_PREVIEW"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "dash-graph-show8.png"))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, img); err != nil {
			t.Fatal(err)
		}
	}
}
