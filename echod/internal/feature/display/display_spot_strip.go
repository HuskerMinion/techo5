//go:build spot

package display

import (
	"image/color"
	"log/slog"
	"math"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/feature/home"
)

// setMusicStrip saves the choice; the Spot has no strip of its own, and hides the row.
func (d *Display) setMusicStrip(i int) { setStrip(nil, i) }

// The star on the round face, mirroring Done on the other side of play and pause.
const starX, starY, starR = center + 84.0, 408.0, 25.0

// spotFaved is the track the star was last pressed for, so the star shows it was saved.
var spotFaved atomic.Value // string

// onStar reports whether a tap at x, y is on the star.
func onStar(x, y int) bool {
	dx, dy := float64(x)-starX, float64(y)-starY
	return dx*dx+dy*dy <= (starR+8)*(starR+8)
}

// favoriteSpot saves what is playing to favorites, and fills the star in once it is saved. A track Music
// Assistant has said about is added to its favorites or, with the star filled, taken out (star_ma.go).
func (d *Display) favoriteSpot() {
	if handled, _, err := maStarPress(spotStarKey(home.Get().Radio())); handled {
		if err != nil {
			slog.Warn("changing the favorite failed", "err", err)
		}
		d.wake()
		return
	}
	if err := home.Get().FavoriteNow(); err != nil {
		slog.Warn("saving to favorites failed", "err", err)
		return
	}
	spotFaved.Store(spotStarKey(home.Get().Radio()))
	d.wake()
}

// spotStarKey is the track the star is pressed for.
func spotStarKey(rd home.Radio) string { return rd.Title + "\x00" + rd.Now }

// spotStarFilled is whether the star is filled for this track: Music Assistant's favorite when it has
// said about the track (star_ma.go), else whether the star was pressed for it. known is Music
// Assistant having said.
func (d *Display) spotStarFilled(rd home.Radio) (filled, known bool) {
	if known, fav := d.maStarNow(rd, spotStarKey(rd)); known {
		return fav, true
	}
	k, _ := spotFaved.Load().(string)
	return k != "" && k == spotStarKey(rd), false
}

// starMark fills a five-pointed star as a fan of triangles from its middle.
func (r *roundRenderer) starMark(cx, cy, rad float64, c color.RGBA) {
	var px, py [10]float64
	for i := range px {
		a := -math.Pi/2 + float64(i)*math.Pi/5
		rr := rad
		if i%2 == 1 {
			rr *= 0.45
		}
		px[i], py[i] = cx+rr*math.Cos(a), cy+rr*math.Sin(a)
	}
	for i := range px {
		j := (i + 1) % len(px)
		r.triangle(cx, cy, px[i], py[i], px[j], py[j], c)
	}
}
