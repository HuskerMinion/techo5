//go:build !dot

package display

import (
	"image"
	"math"
	"sync"
)

// The skins' looks (skin.go), on the Show and the Spot alike: each one's palette and the filter it lays
// over the rows on their way to the panel. The built-in palettes and filter choices come from the skin
// packs in skinpacks/ (skin_packs.go). What a skin draws on the Show's home clock is the Show's
// (skin_show.go, skin_backdrops.go, skin_lcars.go); the Spot takes its palette into its own colors
// (skin_spot.go).

// skinPanel is what the display's panel takes from a skin: the filter over its rows.
type skinPanel interface {
	SetFilter(name string, f func(row []byte, y int))
}

// unskinned takes the skin's filter off the panel for a frame drawn in colors that mean something,
// when plain: the red night clock, red so as not to light the room; on the Show a frame with the header's
// "microphone off" pill or Talk red while live (paint.marked); and on the Spot the red ring that says
// the microphones are off and the mark that says the camera is on. The next frame's applySkin puts the
// filter back.
func unskinned(p skinPanel, plain bool) {
	if plain && p != nil {
		p.SetFilter("", nil)
	}
}

// skinnedCopy is a copy of src as the panel shows it, for a screenshot: through the skin's filter, the
// one-color skins' tint and scanlines, unless the frame went out plain (unskinned). Without it a
// screenshot of E-ink came out in the colors it is drawn in, not the paper and ink.
func skinnedCopy(src *image.RGBA, plain bool) *image.RGBA {
	cp := image.NewRGBA(src.Rect)
	copy(cp.Pix, src.Pix)
	if plain {
		return cp
	}
	w, h := src.Rect.Dx(), src.Rect.Dy()
	if f := skinFilterFor(w, h); f != nil {
		for y := 0; y < h; y++ {
			at := y * cp.Stride
			f(cp.Pix[at:at+w*4], y)
		}
	}
	return cp
}

// skinLook is what a skin brings besides its font: its palette and its filter. Either may be left out.
type skinLook struct {
	theme *theme
	mono  *monoSpec
}

// skinFilterFor is the skin in force's filter for a panel w by h, or nil for none.
func skinFilterFor(w, h int) func(row []byte, y int) {
	_, f := skinFilterOn(w, h)
	return f
}

// skinFilterOn is the skin in force's filter for a panel w by h and its name for SetFilter: the skin's
// value when it has a filter, "" and nil when it has none. The panel keeps a filter whose name is
// unchanged, so an add-on's skin, always "addon:<id>", names its filter only while its pack carries
// one: a pack with the E-ink filter coming after the first frame lays it on, and the add-on stopping,
// or a new pack without it, takes it off.
func skinFilterOn(w, h int) (string, func(row []byte, y int)) {
	sk := skin()
	if spec := skinLookOf(sk).mono; spec != nil {
		return sk, monoFilter(sk, spec, w, h)
	}
	return "", nil
}

// monoSpec is a one-color skin's filter: the color each brightness, 0 to 255, comes out as, and what is
// laid over it.
type monoSpec struct {
	lut [256][3]uint8
	// scan darkens every third row by this much, 0 for none; vignette darkens the edges and corners by
	// this much, as a curved tube's are.
	scan, vignette float64
	// grid lifts the brightness of every grid'th row and column, in the Show 5's pixels, 0 for none.
	grid int
	// dither turns the brightness to four levels, with a 2 by 2 pattern between them.
	dither bool
}

// ramp is a LUT from dark to light along curve's brightness, each channel its own from-to.
func ramp(dark, light uint32, curve float64) (lut [256][3]uint8) {
	d, l := rgb(dark), rgb(light)
	for i := range lut {
		t := math.Pow(float64(i)/255, curve)
		mix := func(a, b uint8) uint8 { return uint8(float64(a) + (float64(b)-float64(a))*t) }
		lut[i] = [3]uint8{mix(d.R, l.R), mix(d.G, l.G), mix(d.B, l.B)}
	}
	return lut
}

var eInkSpec = monoSpec{lut: ramp(0x1b1b1b, 0xeeeae1, 1)}

// monoFilters keeps the filter made for each skin and panel size: its shading is worked out once.
var monoFilters struct {
	mu sync.Mutex
	by map[monoKey]func([]byte, int)
}

type monoKey struct {
	skin string
	w, h int
}

// monoFilter turns a row of RGBA to the skin's color: each pixel's brightness through its LUT, with its
// scanlines, darker edges, grid or dither laid over.
func monoFilter(name string, spec *monoSpec, w, h int) func(row []byte, y int) {
	monoFilters.mu.Lock()
	defer monoFilters.mu.Unlock()
	k := monoKey{name, w, h}
	if f, ok := monoFilters.by[k]; ok {
		return f
	}
	// Shading as 0 to 256: across (by column) and down (by row, the scanlines in it).
	edge := func(i, n int) float64 {
		d := math.Abs(float64(i)+0.5-float64(n)/2) / (float64(n) / 2) // 0 middle, 1 edge
		return 1 - spec.vignette*math.Pow(d, 3)
	}
	across := make([]uint32, w)
	for x := range across {
		across[x] = uint32(256 * edge(x, w))
	}
	down := make([]uint32, h)
	for y := range down {
		v := edge(y, h)
		if spec.scan > 0 && y%3 == 2 {
			v *= 1 - spec.scan
		}
		down[y] = uint32(256 * v)
	}
	grid := 0
	if spec.grid > 0 {
		grid = max(spec.grid*w/960, 4) // in the Show 5's pixels, 960 across
	}
	lut := &spec.lut
	bayer := [2][2]int{{-24, 8}, {24, -8}}
	f := func(row []byte, y int) {
		if y < 0 || y >= h {
			return
		}
		dy := down[y]
		onRow := grid > 0 && y%grid == 0
		for x := 0; x+3 < len(row) && x/4 < w; x += 4 {
			l := int((77*uint32(row[x]) + 150*uint32(row[x+1]) + 29*uint32(row[x+2])) >> 8)
			if grid > 0 && (onRow || (x/4)%grid == 0) {
				l = min(l+34, 255)
			}
			if spec.dither {
				l = min(max(l+bayer[y&1][(x/4)&1], 0), 255)
			}
			c := &lut[l]
			k := dy * across[x/4] // 0 to 65536
			row[x] = uint8(uint32(c[0]) * k >> 16)
			row[x+1] = uint8(uint32(c[1]) * k >> 16)
			row[x+2] = uint8(uint32(c[2]) * k >> 16)
			row[x+3] = 0xff
		}
	}
	if monoFilters.by == nil {
		monoFilters.by = map[monoKey]func([]byte, int){}
	}
	monoFilters.by[k] = f
	return f
}
