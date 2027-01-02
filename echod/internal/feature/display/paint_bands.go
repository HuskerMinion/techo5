//go:build !dot && !spot

package display

import (
	"image"
	"runtime"
	"sync"
)

// A drawn dashboard is painted a pixel at a time on the cores, and scrolling one painted the whole
// page again at every step of the finger on one core: on a Smart Display 8 (8 Cortex-A53) 65 ms of
// an 85 ms frame, the rest the GPU's present, while the other cores sat idle. So the page is painted
// in bands across the screen, one core each: every band goes through the whole page as it always
// did, laying it out the same, but its canvas is its band of the screen (a sub-image of the same
// pixels), and every drawing call keeps to its canvas. A band's pixels are the ones the whole page
// would have put there, byte for byte (TestBandsPaintTheSamePixels).
//
// The first band is painted by the renderer's own paint, so the tiles' places, the scroll's extent
// and whatever else the frame records are what they always were; the others by paints of their own,
// kept between frames (each keeps its own cards, card_keep.go), whose records are let go.
//
// Not in bands, and painted whole as before: a page with anything that is worked out from the whole
// screen or keeps a state of its own across the page. The skin's frost (a blur of the whole
// backdrop), a skin's picture or slideshow behind the page (fitted to the canvas), weather moving
// over the page's pictures (picWeather keeps what it drew), words over a photo (overPhoto), and a
// round panel.

// bandsMost is the most bands a page is painted in: a core each, with the cores' others (the
// microphones, the wake word, the speaker) left theirs.
const bandsMost = 4

// paintBands is how many bands a page is painted in on this device: half the cores, at most
// bandsMost; 1 paints it whole. A variable for the tests.
var paintBands = min(bandsMost, max(1, runtime.NumCPU()/2))

// bandPaints are the paints of the bands after the first, kept between frames.
type bandPaints struct {
	paints []*paint
}

// banded reports whether the page about to be painted may be painted in bands.
func (r *paint) banded() bool {
	if paintBands < 2 || r.round || r.over.record || r.over.photo != nil || r.picSky.fx != fxNone {
		return false
	}
	if r.dst.Rect.Dy() < 2*paintBands {
		return false
	}
	if p := skinPack(); p != nil {
		if p.Card.Blur > 0 {
			return false
		}
		switch p.Background.Kind {
		case "", "color":
		default:
			return false
		}
	}
	return true
}

// inBands runs page once for each band of the canvas, at once on as many cores, paint being the
// renderer's own paint for the first band and a band's own for each other; page must paint with the
// paint it is given only. With bands not to be had (banded), page paints the whole canvas with r.
func (r *paint) inBands(kept *bandPaints, page func(p *paint)) {
	if !r.banded() {
		page(r)
		return
	}
	n := paintBands
	full := r.dst
	for len(kept.paints) < n-1 {
		kept.paints = append(kept.paints, &paint{})
	}
	edge := func(i int) int { return full.Rect.Min.Y + full.Rect.Dy()*i/n }
	var wg sync.WaitGroup
	for i := 1; i < n; i++ {
		b := kept.paints[i-1]
		r.bandOf(b, full.SubImage(image.Rect(full.Rect.Min.X, edge(i), full.Rect.Max.X, edge(i+1))).(*image.RGBA))
		wg.Add(1)
		go func() {
			defer wg.Done()
			page(b)
		}()
	}
	r.dst = full.SubImage(image.Rect(full.Rect.Min.X, edge(0), full.Rect.Max.X, edge(1))).(*image.RGBA)
	page(r)
	r.dst = full
	wg.Wait()
	for _, b := range kept.paints[:n-1] {
		b.dst = nil // the canvas is the renderer's, not the band's to hold on to
		r.marked = r.marked || b.marked
	}
}

// bandOf readies b to paint band, a part of r's canvas, as r would: every setting of r's that drawing
// reads is b's too. What drawing records (the tap zones and the like) and what it keeps between
// frames (the cards, the frost, a raindrop's glass) stay b's own. TestBandOfTakesEveryField holds
// every field of paint to one of the two.
func (r *paint) bandOf(b *paint, band *image.RGBA) {
	b.dst = band
	b.w, b.h = r.w, r.h
	b.cardMax, b.pickMax = r.cardMax, r.pickMax
	b.fc, b.round, b.rowCard = r.fc, r.round, r.rowCard
	b.picSky = r.picSky
	b.marked, b.footAt = r.marked, r.footAt
	b.font, b.fontGen, b.textSize = r.font, r.fontGen, r.textSize
	b.bigTiles, b.nameBelow, b.dashSlideshow = r.bigTiles, r.nameBelow, r.dashSlideshow
	b.sNum, b.sDen = r.sNum, r.sDen
	b.over, b.press, b.oneTint = r.over, r.press, r.oneTint
	b.kept.off = r.kept.off
	b.pending = b.pending[:0]
}

// bandOwn are the fields of paint a band keeps its own (bandOf); bandShared those it takes from the
// paint it paints for.
var (
	bandOwn = []string{"zmu", "zones", "pending", "glass", "onBackdrop", "frostPix", "frostKept", "kept",
		"dashTiles", "dashContent", "roomsAt", "colorZones", "colorCard", "mediaZones", "mediaCard", "mediaPages",
		"mediaSpeakerPages", "captionsAt", "longerAt", "wordsFade"}
	bandShared = []string{"dst", "w", "h", "cardMax", "pickMax", "fc", "round", "rowCard", "picSky", "marked",
		"footAt", "font", "fontGen", "textSize", "bigTiles", "nameBelow", "dashSlideshow", "sNum", "sDen", "over",
		"press", "oneTint"}
)
