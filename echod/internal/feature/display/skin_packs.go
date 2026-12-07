//go:build !dot

package display

import (
	"embed"
	"fmt"
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// The built-in skins live as JSON skin packs in skinpacks/, embedded in the binary and parsed at
// package init through lib/skinpack so they go through the same validation as any uploaded pack.

//go:embed skinpacks/*.json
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
}

// skinPacks holds each parsed built-in skin pack by its config id.
var skinPacks map[string]*skinpack.Pack

// skinKnownFont reports whether a skin pack may draw in name: every font on offer in the picker,
// plus the skin-only fonts (fonts.Antonio, fonts.C64) that fonts.Face supports.
func skinKnownFont(name string) bool {
	return fonts.Known(name) || name == fonts.Antonio || name == fonts.C64
}

func init() {
	skins = make([]skinChoice, 0, len(builtinSkinOrder)+1)
	skins = append(skins, skinChoice{label: "None", value: skinNone})
	skinLooks = make(map[string]skinLook, len(builtinSkinOrder))
	skinPacks = make(map[string]*skinpack.Pack, len(builtinSkinOrder))

	opt := skinpack.Options{KnownFont: skinKnownFont}
	for _, id := range builtinSkinOrder {
		data, err := embeddedSkinPacks.ReadFile("skinpacks/" + id + ".json")
		if err != nil {
			panic(fmt.Sprintf("display: read built-in skin pack %q: %v", id, err))
		}
		pack, warnings, err := skinpack.Parse(data, nil, opt)
		if err != nil {
			panic(fmt.Sprintf("display: parse built-in skin pack %q: %v", id, err))
		}
		if len(warnings) > 0 {
			panic(fmt.Sprintf("display: built-in skin pack %q warned: %s", id, strings.Join(warnings, "; ")))
		}
		if pack.ID != id {
			panic(fmt.Sprintf("display: built-in skin pack %q has id %q", id, pack.ID))
		}

		skins = append(skins, skinChoice{label: pack.Name, value: pack.ID, font: pack.Font})
		skinPacks[pack.ID] = pack

		th := preset(pack.Name, pack.Colors.Ground, pack.Colors.Accent, pack.Colors.Text, pack.Colors.Dim, pack.Colors.Rules)
		look := skinLook{theme: &th}
		if pack.Filter == "eink" {
			look.mono = &eInkSpec
		}
		skinLooks[pack.ID] = look
	}
}

// skinPack is the parsed skin pack for the skin in force, or nil when no skin is on.
func skinPack() *skinpack.Pack {
	return skinPacks[skin()]
}

// skinBackdropName is the home clock backdrop name for the skin in force, or "" for none.
func skinBackdropName() string {
	p := skinPack()
	if p == nil || p.Clock.Backdrop == "none" {
		return ""
	}
	return p.Clock.Backdrop
}
