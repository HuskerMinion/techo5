package main

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/feature/display"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// skinViews are the views RenderSkinPack draws, in the order they are written to disk.
var skinViews = []string{"clock", "dashboard", "settings", "drawer"}

// fakeSkin is the fake's side of add-on skins (serve.Skin): it reports which fonts the device
// ships, logs the pack that was set or cleared, and draws the pack's views when -png is given.
type fakeSkin struct{ d *fake }

// SkinFont reports whether the device ships name for a skin pack to draw in.
func (fakeSkin) SkinFont(name string) bool { return display.SkinFontKnown(name) }

// SkinChanged logs the add-on's skin pack (or that it is gone) and writes preview PNGs when -png
// is set.
func (f fakeSkin) SkinChanged(id string) {
	sp, ok := f.d.srv.SkinPack(id)
	if !ok {
		f.d.say("the skin is gone; the screen wears no skin")
		return
	}
	p := sp.Pack
	font := p.Font
	if font == "" {
		font = "the screen's font"
	}
	fill := p.Card.Fill
	if fill == "" {
		fill = "default"
	}
	radius := "default"
	if p.Card.RadiusSet {
		radius = fmt.Sprintf("%g", p.Card.Radius)
	}
	bg := p.Background.Kind
	if bg == "" {
		bg = "color"
	}
	files := "none"
	if len(p.Files) > 0 {
		names := make([]string, 0, len(p.Files))
		for n := range p.Files {
			names = append(names, n)
		}
		slices.Sort(names)
		files = strings.Join(names, ", ")
	}
	f.d.say("the skin is set: %q (%s); colors ground #%06x accent #%06x text #%06x dim #%06x rules #%06x; font %s; card fill %s radius %s; background %s; files %s",
		p.Name, p.ID,
		p.Colors.Ground, p.Colors.Accent, p.Colors.Text, p.Colors.Dim, p.Colors.Rules,
		font, fill, radius, bg, files)
	f.draw(p)
}

// draw writes each view of the skin, as a Show draws it, beside the -png path: NAME-skin-VIEW.png.
func (f fakeSkin) draw(p *skinpack.Pack) {
	d := f.d
	if d.draw.to == "" {
		return
	}
	screen := d.draw.size
	if screen == "" || screen == "spot" {
		screen = "show8"
	}
	d.drawMu.Lock()
	defer d.drawMu.Unlock()
	imgs, err := display.RenderSkinPack(screen, p)
	if err != nil {
		d.say("the skin could not be drawn: %v", err)
		return
	}
	ext := filepath.Ext(d.draw.to)
	base := strings.TrimSuffix(d.draw.to, ext)
	for _, view := range skinViews {
		path := base + "-skin-" + view + ext
		w, err := os.Create(path)
		if err == nil {
			err = png.Encode(w, imgs[view])
			if cerr := w.Close(); err == nil {
				err = cerr
			}
		}
		if err != nil {
			d.say("the skin could not be written: %v", err)
			return
		}
	}
	d.say("drew the skin's views, as a %s draws them, to %s", screen, base+"-skin-*"+ext)
}
