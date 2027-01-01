//go:build spot

package display

import (
	"fmt"
	"image"
	"testing"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// BenchmarkSpotSheetScroll is one frame of the settings screen while a finger drags it: every frame of
// the drag draws the whole screen again at the next scroll offset, so this is what sets how smoothly the
// page follows the finger.
func BenchmarkSpotSheetScroll(b *testing.B) {
	for _, cat := range []category{catDisplay, catSound, catConnections, catGeneral} {
		b.Run(fmt.Sprint("cat", int(cat)), func(b *testing.B) {
			r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
			s := spotScene(cat)
			r.draw(s)
			_, most := r.scrollLimits()
			most = max(most, r.cardMax)
			b.ResetTimer()
			for i := range b.N {
				s.sheet.st.cardScroll = scrollAt(i, most)
				r.draw(s)
			}
		})
	}
}

// BenchmarkSpotDashScroll is one frame of a drawn dashboard of a dozen tiles while a finger scrolls it.
func BenchmarkSpotDashScroll(b *testing.B) {
	var tiles []dashboard.Tile
	for i := range 12 {
		t := dashboard.Tile{Entity: fmt.Sprintf("sensor.s%d", i), Name: fmt.Sprintf("Sensor %d", i), Icon: "thermometer", Value: "21.5 °C"}
		if i%3 == 0 {
			t = dashboard.Tile{Entity: fmt.Sprintf("light.l%d", i), Name: fmt.Sprintf("Light %d", i), Icon: "lightbulb", Value: "On", On: true,
				Tap: &dashboard.Action{Entity: fmt.Sprintf("light.l%d", i), Service: "light.toggle"}}
		}
		tiles = append(tiles, t)
	}
	drawn := dashboard.Drawn{Sections: []dashboard.Section{{Blocks: []dashboard.Block{
		{Gauge: &dashboard.Gauge{Name: "Print progress", Value: "Unavailable"}},
		{Tiles: tiles},
	}}}}
	at := time.Date(2026, 12, 18, 9, 0, 0, 0, time.Local)
	r := newRoundRenderer(image.NewRGBA(image.Rect(0, 0, side, side)))
	s := roundScene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: drawn}
	r.draw(s)
	_, content := r.dash()
	most := max(content-r.h, 1)
	b.ResetTimer()
	for i := range b.N {
		s.dashScroll = scrollAt(i, most)
		r.draw(s)
	}
}

// scrollAt walks 0 to most and back, 7 pixels a frame: a slow drag, where every frame is new.
func scrollAt(i, most int) int {
	if most <= 0 {
		return 0
	}
	p := (i * 7) % (2 * most)
	if p > most {
		p = 2*most - p
	}
	return p
}
