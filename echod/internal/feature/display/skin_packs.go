//go:build !dot

package display

import (
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// The built-in skins live as JSON skin packs in skinpacks/, with optional per-pack assets in
// skinpacks/<id>/, embedded in the binary and parsed at package init through lib/skinpack so they
// go through the same validation as any uploaded pack.

//go:embed skinpacks
var embeddedSkinPacks embed.FS

// builtinSkinOrder sets the order the built-in skins appear after None in skins.
var builtinSkinOrder = []string{
	skinLCARS,
	skinEInk,
	skinSynthwave,
	skinHAL,
	skinC64,
	skinBASIC,
	skinPrairie,
	skinControl,
	skinPlain,
	skinEarthrise,
	skinFieldNotes,
	skinJarvis,
}

// skinKnownFont reports whether a skin pack may draw in name: every font on offer in the picker,
// plus the skin-only fonts (fonts.Antonio, fonts.C64) that fonts.Face supports.
func skinKnownFont(name string) bool {
	return fonts.Known(name) || name == fonts.Antonio || name == fonts.C64
}

// SkinFontKnown reports whether a skin pack may draw in name: every font on offer in the picker
// plus the skin-only fonts that the display supports.
func SkinFontKnown(name string) bool { return skinKnownFont(name) }

// loadSkinPackFiles reads extra files bundled for pack id from skinpacks/<id>/ in fsys, keyed by
// each file's base name. A missing directory is not an error and returns nil.
func loadSkinPackFiles(fsys fs.FS, id string) (map[string][]byte, error) {
	dir := path.Join("skinpacks", id)
	entries, err := fs.ReadDir(fsys, dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	files := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := fs.ReadFile(fsys, path.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		files[e.Name()] = data
	}
	if len(files) == 0 {
		return nil, nil
	}
	return files, nil
}

// loadSkinPackFromFS reads skinpacks/<id>.json and any files in skinpacks/<id>/ from fsys and
// parses them through skinpack.Parse.
func loadSkinPackFromFS(fsys fs.FS, id string, opt skinpack.Options) (*skinpack.Pack, []string, error) {
	data, err := fs.ReadFile(fsys, path.Join("skinpacks", id+".json"))
	if err != nil {
		return nil, nil, err
	}
	files, err := loadSkinPackFiles(fsys, id)
	if err != nil {
		return nil, nil, err
	}
	return skinpack.Parse(data, files, opt)
}

// builtinSkins are the built-in packs, loaded when the package's variables are, not in an init: the
// Screen skin select is made while variables are set up (skinOptions reads skins), and Go sets each
// variable after those it reads, so the skins are there for it.
var builtinSkins = loadBuiltinSkins()

// The skins table, the looks and the packs, from builtinSkins.
var (
	skins     = builtinSkins.choices
	skinLooks = builtinSkins.looks
	skinPacks = builtinSkins.packs
)

// skinSet is what the built-in packs make: the select's choices, None first, and each one's look and
// pack by id.
type skinSet struct {
	choices []skinChoice
	looks   map[string]skinLook
	packs   map[string]*skinpack.Pack
}

// loadBuiltinSkins parses every built-in pack; one that does not parse, or warns, is a bug that every
// test run catches, so it panics.
func loadBuiltinSkins() skinSet {
	set := skinSet{
		choices: make([]skinChoice, 0, len(builtinSkinOrder)+1),
		looks:   make(map[string]skinLook, len(builtinSkinOrder)),
		packs:   make(map[string]*skinpack.Pack, len(builtinSkinOrder)),
	}
	set.choices = append(set.choices, skinChoice{label: "None", value: skinNone})
	opt := skinpack.Options{KnownFont: skinKnownFont}
	for _, id := range builtinSkinOrder {
		pack, warnings, err := loadSkinPackFromFS(embeddedSkinPacks, id, opt)
		if err != nil {
			panic(fmt.Sprintf("display: parse built-in skin pack %q: %v", id, err))
		}
		if len(warnings) > 0 {
			panic(fmt.Sprintf("display: built-in skin pack %q warned: %s", id, strings.Join(warnings, "; ")))
		}
		if pack.ID != id {
			panic(fmt.Sprintf("display: built-in skin pack %q has id %q", id, pack.ID))
		}
		set.choices = append(set.choices, skinChoice{label: pack.Name, value: pack.ID, font: pack.Font})
		set.packs[pack.ID] = pack
		set.looks[pack.ID] = packLook(pack)
	}
	return set
}

// packLook is a pack's look: its theme from its five colors, and the e-ink filter when it asks.
func packLook(pack *skinpack.Pack) skinLook {
	th := preset(pack.Name, pack.Colors.Ground, pack.Colors.Accent, pack.Colors.Text, pack.Colors.Dim, pack.Colors.Rules)
	look := skinLook{theme: &th}
	if pack.Filter == "eink" {
		look.mono = &eInkSpec
	}
	return look
}

// skinPack is the parsed skin pack for the skin in force, or nil when no skin is on.
func skinPack() *skinpack.Pack {
	return skinPackOf(skin())
}

// skinBackdropName is the home clock backdrop name for the skin in force, or "" for none.
func skinBackdropName() string {
	p := skinPack()
	if p == nil || p.Clock.Backdrop == "none" {
		return ""
	}
	return p.Clock.Backdrop
}
