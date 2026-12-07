//go:build !dot

package display

import (
	"io"
	"log/slog"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"
	"golang.org/x/image/font"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/setup"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
)

// The screen's font (#116): every word the screen draws, in Go, the font it has always used, or one
// of the others lib/fonts offers. Icons keep their own font. Chosen under Display on the screen, as
// Screen font in Home Assistant, or on the setup page, and shown at once: each renderer looks at the
// choice as it starts a frame and makes its faces again when it has changed (useFont), and the faces
// kept outside a renderer are kept per font.

// screenFont is the font in force, as config keeps it; one this build does not offer is Go.
func screenFont() string {
	v := config.Get().Screen.Font
	if !fonts.Known(v) {
		return fonts.Go
	}
	return v
}

// fontIndex is the font in force among fonts.Families.
func fontIndex() int { return fonts.Index(config.Get().Screen.Font) }

// fontFace is the screen font named at px pixels, regular or bold. A font that cannot be made is
// logged and drawn in Go instead; nil only if Go cannot be made either, which draws nothing, as a face
// that failed always has here.
func fontFace(name string, bold bool, px float64) font.Face {
	f, err := fonts.Face(name, bold, px)
	if err == nil {
		return f
	}
	slog.Error("making a font face failed", "font", name, "size", px, "err", err)
	if name == fonts.Go {
		return nil
	}
	return fontFace(fonts.Go, bold, px)
}

// fontRow is the setting on the screen, under Display. A skin with a font of its own draws in that, and
// the row says the one chosen waits for the skin to come off.
func fontRow() settingRow {
	sub := tr("font_description")
	if skinList()[skinIndex()].font != "" {
		sub = tr("skin_keeps")
	}
	return settingRow{id: "font", label: tr("font_label"), sub: sub, kind: ctlChoice, value: fonts.Names()[fontIndex()]}
}

func fontPicker() (pickerView, bool) {
	return pickerView{title: tr("font_label"), opts: fonts.Names(), cur: fontIndex()}, true
}

// setFont saves the screen's font and shows it at once, so it can be chosen while looking.
func (d *Display) setFont(i int) {
	all := fonts.Families()
	if i < 0 || i >= len(all) {
		return
	}
	if err := config.Set().Screen().Font(all[i].Value); err != nil {
		slog.Error("saving the screen font failed", "err", err)
		return
	}
	slog.Info("screen: font", "font", all[i].Name)
	if d.fontSel != nil {
		d.fontSel.Set(all[i].Name)
	}
	d.wake()
}

// fontSelect is Screen font in Home Assistant.
func fontSelect(d *Display) (*esphome.Select, *component.Options) {
	s := &esphome.Select{
		Base: esphome.Base{
			ObjectID: "screen_font",
			Name:     "Screen font",
			Icon:     "mdi:format-font",
			Category: esphome.CategoryConfig,
		},
		Options: fonts.Names(),
	}
	opts := component.NewOptions(s)
	s.OnCommand = func(v string) {
		for i, n := range fonts.Names() {
			if n == v {
				d.setFont(i)
				return
			}
		}
	}
	return s, opts
}

// restoreFonts scans the fonts folder at startup before publishing options and state, so a saved custom
// font is offered and stays selected across restarts and updates (#839).
func (d *Display) restoreFonts() {
	fonts.Rescan()
	names := fonts.Names()
	if d.fontOpts != nil {
		d.fontOpts.Restore(names)
	}
	if d.fontSel != nil {
		d.fontSel.Set(names[fontIndex()])
	}
	d.fontsReady.Store(true)
}

// syncFonts updates Home Assistant's Screen font select when the fonts folder changes, asking the API
// server to relist when the option list changed after startup (#839).
func (d *Display) syncFonts() {
	names := fonts.Names()
	changed := d.fontOpts != nil && d.fontOpts.Set(names)
	if d.fontSel != nil {
		d.fontSel.Set(names[fontIndex()])
	}
	if changed && d.fontsReady.Load() {
		component.Relist.Emit(struct{}{})
	}
}

// ownFonts is the fonts folder as the setup page lists it.
func ownFonts() []setup.OwnFont {
	var out []setup.OwnFont
	for _, o := range fonts.Own() {
		out = append(out, setup.OwnFont{File: o.File, Size: o.Size, Name: o.Name, Problem: o.Problem})
	}
	return out
}

// addOwnFont keeps a font file sent from the setup page and offers it at once.
func (d *Display) addOwnFont(name string, r io.Reader) error {
	if err := fonts.AddOwn(name, r); err != nil {
		return err
	}
	d.syncFonts()
	d.wake()
	return nil
}

// removeOwnFont deletes one, resetting Screen.Font to Go if it was the active primary font (#839), and
// draws without it at once.
func (d *Display) removeOwnFont(file string) error {
	if err := fonts.RemoveOwn(file); err != nil {
		return err
	}
	if config.Get().Screen.Font == fonts.OwnValue(file) {
		if err := config.Set().Screen().Font(fonts.Go); err != nil {
			slog.Error("resetting removed screen font failed", "err", err)
		}
	}
	d.syncFonts()
	d.wake()
	return nil
}

// fontKey is a set of faces' fonts, for keeping them: the screen font's name, the generation of the
// owner's own fonts (lib/fonts.Generation) they were made with, and the text size they were drawn at
// (textSize).
type fontKey struct {
	name string
	gen  uint64
	size int
}

// face is k's font at px of the layout's pixels, regular or bold, drawn at k's text size: what makes
// every face for the screen's words, so all of them follow the setting alike.
func (k fontKey) face(bold bool, px float64) font.Face {
	if k.size > 0 {
		px *= float64(k.size) / 100
	}
	return fontFace(k.name, bold, px)
}

// keptFonts is how many fonts' faces the caches below keep before starting again.
const keptFonts = 4

// sheetFaceCache is facesFor's faces, per font.
var sheetFaceCache struct {
	mu    sync.Mutex
	faces map[fontKey]sheetFaces
}

// facesFor is the settings screen's faces at the sizes the layout was drawn for, in the font k names,
// made once per font.
func facesFor(k fontKey) sheetFaces {
	sheetFaceCache.mu.Lock()
	defer sheetFaceCache.mu.Unlock()
	if f, ok := sheetFaceCache.faces[k]; ok {
		return f
	}
	f := sheetFacesAt(k, func(n int) int { return n })
	sheetFaceCache.faces = roomFor(sheetFaceCache.faces, k)
	sheetFaceCache.faces[k] = f
	return f
}

// roomFor makes room in a cache of faces for k's: faces made with the owner's own fonts as they were
// before (another generation) go at once, so a font of one's own that was removed or replaced is not
// kept open by them, and the rest once keptFonts fonts' faces are kept.
func roomFor[V any](m map[fontKey]V, k fontKey) map[fontKey]V {
	if m == nil || len(m) >= keptFonts {
		return map[fontKey]V{}
	}
	for old := range m {
		if old.gen != k.gen {
			delete(m, old)
		}
	}
	return m
}

// fontChanged is whether the screen font, the owner's own fonts or the text size have changed since
// a paint's faces were made, looking at the fonts folder now and then (lib/fonts.Refresh).
func (p *paint) fontChanged() (fontKey, bool) {
	fonts.Refresh()
	k := fontKey{drawnFont(), fonts.Generation(), textSize()}
	return k, k != p.faceKey()
}

// faceKey is the fonts a paint's faces are made in.
func (p *paint) faceKey() fontKey { return fontKey{p.font, p.fontGen, p.textSize} }
