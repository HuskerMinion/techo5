//go:build !dot && !spot

package display

import (
	"bytes"
	"fmt"
	"image"
	"reflect"
	"slices"
	"testing"
	"time"
	"unsafe"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/dashboard"
)

// Every field of paint is either a setting a band takes from the paint it paints for or something it
// keeps its own: a field added later and in neither would be a band's zero value, and a page drawn
// in bands not the page drawn whole.
func TestBandOfTakesEveryField(t *testing.T) {
	typ := reflect.TypeOf(paint{})
	for i := range typ.NumField() {
		name := typ.Field(i).Name
		own, shared := slices.Contains(bandOwn, name), slices.Contains(bandShared, name)
		if own == shared {
			t.Errorf("paint.%s: own %v, shared %v; it must be one of the two (paint_bands.go)", name, own, shared)
		}
	}
	// And bandOf does take every shared one: a paint whose shared fields are all set, banded, has
	// them all set the same.
	var r paint
	v := reflect.ValueOf(&r).Elem()
	for _, name := range bandShared {
		f := open(v.FieldByName(name))
		switch f.Kind() {
		case reflect.Int, reflect.Int64:
			f.SetInt(7)
		case reflect.Uint64:
			f.SetUint(7)
		case reflect.Bool:
			f.SetBool(true)
		case reflect.String:
			f.SetString("x")
		case reflect.Pointer:
			f.Set(reflect.New(f.Type().Elem()))
		case reflect.Struct:
			if f.Type() == reflect.TypeOf(image.Rectangle{}) {
				f.Set(reflect.ValueOf(image.Rect(1, 2, 3, 4)))
			}
		}
	}
	r.picSky.fx, r.press.seq, r.over.record = fxRain, 9, true
	var b paint
	r.bandOf(&b, r.dst)
	bv := reflect.ValueOf(&b).Elem()
	for _, name := range bandShared {
		if !reflect.DeepEqual(open(v.FieldByName(name)).Interface(), open(bv.FieldByName(name)).Interface()) {
			t.Errorf("bandOf leaves paint.%s as it was", name)
		}
	}
}

// open is f, a field of a value that can be addressed, as one that may be read and set although it
// is not exported.
func open(f reflect.Value) reflect.Value {
	return reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem()
}

// bandPages are the dashboards painted both ways: tiles of every kind, the fidelity views, the
// sheets' own cards, a page with a picture.
func bandPages() map[string]dashboard.Drawn {
	return map[string]dashboard.Drawn{
		"preview":   skinCardsPreviewDashboard(),
		"alarm":     alarmPanels(),
		"climate":   thermostats(),
		"markdown":  markdownView(),
		"icons":     iconsView(),
		"forecast":  forecastView(),
		"controls":  fourControls(),
		"fans":      fans(),
		"picture":   rainyPage(false),
		"lone pic":  rainyPage(true),
		"tall page": tallBandPage(),
	}
}

// tallBandPage is a page of many tiles, so the bands' edges fall through tiles, badges and words.
func tallBandPage() dashboard.Drawn {
	var tiles []dashboard.Tile
	for i := range 30 {
		t := dashboard.Tile{Entity: fmt.Sprintf("sensor.s%d", i), Name: fmt.Sprintf("Sensor %d", i), Icon: "thermometer", Value: "21.5 °C"}
		if i%3 == 0 {
			t = dashboard.Tile{Entity: fmt.Sprintf("light.l%d", i), Name: fmt.Sprintf("Light %d", i), Icon: "lightbulb", Value: "On", On: true,
				Tap: &dashboard.Action{Entity: fmt.Sprintf("light.l%d", i), Service: "light.toggle"}}
		}
		tiles = append(tiles, t)
	}
	return dashboard.Drawn{Sections: []dashboard.Section{
		{Blocks: []dashboard.Block{{Heading: "Lights"}, {Tiles: tiles[:15]}}},
		{Blocks: []dashboard.Block{{Heading: "Sensors"}, {Tiles: tiles[15:]}}},
	}}
}

// A page painted in bands is the page painted whole: every pixel, in every skin, light and dark, at
// every tile size and layout, scrolled along; and its tiles are where they were, for the taps.
func TestBandsPaintTheSamePixels(t *testing.T) {
	oldPreview, oldBands := skinPreview, paintBands
	w, a, c, d, e := walnut, amber, cream, dim, ember
	defer func() {
		skinPreview, walnut, amber, cream, dim, ember, paintBands = oldPreview, w, a, c, d, e, oldBands
	}()
	skins := append([]string{skinNone}, builtinSkinOrder...)
	if testing.Short() {
		skins = []string{skinNone, skinFieldNotes, skinPlain}
	}
	at := time.Date(2026, 10, 4, 14, 7, 0, 0, time.Local)
	for _, sk := range skins {
		skinPreview = sk
		applyTheme(current())
		for name, page := range bandPages() {
			for _, size := range []string{"", "large", "fill"} {
				for _, layout := range []string{"", "below"} {
					s := scene{now: at, phase: "idle", showDash: true, dashMode: config.DashboardDrawn, drawn: page,
						dashTiles: size, dashLayout: layout}
					whole := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
					banded := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
					for _, scroll := range []int{0, 7, 13, 61, 0, 7, 140, 333} {
						s.dashScroll = scroll
						paintBands = 1
						whole.draw(s)
						paintBands = 4
						banded.draw(s)
						what := fmt.Sprintf("%q %s size %q layout %q scroll %d", sk, name, size, layout, scroll)
						if !bytes.Equal(whole.dst.Pix, banded.dst.Pix) {
							t.Fatalf("%s: the bands' pixels are not the page's (%d differ)", what, differ(whole.dst, banded.dst))
						}
						wt, wc := whole.dash()
						bt, bc := banded.dash()
						if wc != bc || !reflect.DeepEqual(wt, bt) {
							t.Fatalf("%s: tiles %v (%d) in bands, %v (%d) whole", what, bt, bc, wt, wc)
						}
					}
				}
			}
		}
	}
}

func differ(a, b *image.RGBA) int {
	n := 0
	for i := 0; i+3 < len(a.Pix); i += 4 {
		if !bytes.Equal(a.Pix[i:i+4], b.Pix[i:i+4]) {
			n++
		}
	}
	return n
}

// The pages a band is not for are painted whole: each case, and nothing in bands under it.
func TestBandsOnlyWhereTheyPaintTheSame(t *testing.T) {
	oldBands := paintBands
	defer func() { paintBands = oldBands }()
	paintBands = 4
	r := newRenderer(image.NewRGBA(image.Rect(0, 0, showWide, showHigh)))
	if !r.banded() {
		t.Fatal("a plain page is not painted in bands")
	}
	r.picSky.fx = fxRain
	if r.banded() {
		t.Error("weather over the pictures, painted in bands")
	}
	r.picSky.fx = fxNone
	r.over.record = true
	if r.banded() {
		t.Error("the words over a photo's first pass, painted in bands")
	}
	r.over.record = false
	paintBands = 1
	if r.banded() {
		t.Error("one band is the page whole")
	}
}
