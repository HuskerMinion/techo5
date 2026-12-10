//go:build !dot

package display

import (
	"io/fs"
	"path/filepath"
	"strings"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/fonts"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Every embedded skin pack parses cleanly with no warnings, every skin constant other than
// skinNone has a matching pack, and every embedded pack's id is one of those constants.
func TestEmbeddedSkinPacksMatchConstants(t *testing.T) {
	entries, err := fs.ReadDir(embeddedSkinPacks, "skinpacks")
	if err != nil {
		t.Fatalf("read embedded skinpacks dir: %v", err)
	}

	constants := []string{
		skinLCARS, skinEInk, skinSynthwave, skinHAL, skinC64,
		skinBASIC, skinControl, skinPrairie, skinPlain, skinEarthrise,
		skinFieldNotes, skinJarvis,
	}
	allowed := make(map[string]bool, len(constants))
	for _, id := range constants {
		allowed[id] = true
	}

	opt := skinpack.Options{KnownFont: skinKnownFont}
	embedded := make(map[string]bool, len(entries))
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() {
			if !allowed[name] {
				t.Errorf("unexpected directory %q in skinpacks/", name)
			}
			continue
		}
		if !strings.HasSuffix(name, ".json") {
			t.Errorf("unexpected entry %q in skinpacks/", name)
			continue
		}
		id := strings.TrimSuffix(name, ".json")
		pack, warnings, err := loadSkinPackFromFS(embeddedSkinPacks, id, opt)
		if err != nil {
			t.Errorf("%s: Parse failed: %v", name, err)
			continue
		}
		if len(warnings) > 0 {
			t.Errorf("%s: unexpected warnings: %v", name, warnings)
		}
		if want := pack.ID + ".json"; name != want {
			t.Errorf("%s: pack id %q does not match file name", name, pack.ID)
		}
		embedded[pack.ID] = true
	}

	for _, id := range constants {
		if !embedded[id] {
			t.Errorf("skin constant %q has no embedded pack", id)
		}
		if skinPacks[id] == nil {
			t.Errorf("skin constant %q is missing from skinPacks", id)
		}
	}
	for id := range embedded {
		if !allowed[id] {
			t.Errorf("embedded pack %q has no matching skin constant", id)
		}
	}
	for id := range skinPacks {
		if !allowed[id] {
			t.Errorf("skinPacks entry %q has no matching skin constant", id)
		}
	}
}

// The built-in skins table, looks map, filters, and clock backdrops match the pre-pack refactor
// values exactly.
func TestBuiltinSkinsTableAndLooks(t *testing.T) {
	wantSkins := []skinChoice{
		{label: "None", value: skinNone, font: ""},
		{label: "LCARS", value: skinLCARS, font: fonts.Antonio},
		{label: "E-ink", value: skinEInk, font: ""},
		{label: "Synthwave", value: skinSynthwave, font: "exo"},
		{label: "HAL 9000", value: skinHAL, font: ""},
		{label: "Commodore 64", value: skinC64, font: fonts.C64},
		{label: "TECHO5 BASIC", value: skinBASIC, font: fonts.C64},
		{label: "Prairie", value: skinPrairie, font: "overpass"},
		{label: "Control room", value: skinControl, font: "inter"},
		{label: "Big and plain", value: skinPlain, font: "inter"},
		{label: "Earthrise", value: skinEarthrise, font: "inter"},
		{label: "Field notes", value: skinFieldNotes, font: "googlesansflex"},
		{label: "Jarvis", value: skinJarvis, font: "saira"},
	}
	if len(skins) != len(wantSkins) {
		t.Fatalf("len(skins) = %d, want %d", len(skins), len(wantSkins))
	}
	for i, want := range wantSkins {
		if skins[i] != want {
			t.Errorf("skins[%d] = %+v, want %+v", i, skins[i], want)
		}
	}

	wantLooks := []struct {
		id       string
		theme    theme
		mono     *monoSpec
		backdrop string
	}{
		{skinLCARS, preset("LCARS", 0x000000, 0xff9900, 0xffcc99, 0xcc99cc, 0x9999ff), nil, "lcars"},
		{skinEInk, preset("E-ink", 0xf2f2f2, 0x000000, 0x1e1e1e, 0x5a5a5a, 0xbdbdbd), &eInkSpec, ""},
		{skinSynthwave, preset("Synthwave", 0x1a0b2e, 0xff3b79, 0xfde7ff, 0xb967ff, 0x05d9e8), nil, "synthwave"},
		{skinHAL, preset("HAL 9000", 0x050505, 0xff2a1a, 0xe2e2e2, 0x8c8c8c, 0x3a3a3a), nil, "hal"},
		{skinC64, preset("Commodore 64", 0x3e3196, 0xffffff, 0xd8d3f4, 0xc7c1eb, 0x7a6ccf), nil, "c64"},
		{skinBASIC, preset("TECHO5 BASIC", 0x3e3196, 0xffffff, 0xd8d3f4, 0xc7c1eb, 0x7a6ccf), nil, "basic"},
		{skinPrairie, preset("Prairie", 0x0e1a30, 0xf4c45a, 0xfbf5e6, 0xcdd3e0, 0x2f4266), nil, "prairie"},
		{skinControl, preset("Control room", 0x111418, 0x52e07c, 0xf4f6f8, 0xbcc3cc, 0x3b434d), nil, "controlroom"},
		{skinPlain, preset("Big and plain", 0x000000, 0xffd60a, 0xffffff, 0xe6e6e6, 0x5a5a5a), nil, ""},
		{skinEarthrise, preset("Earthrise", 0x000000, 0x7fb2ff, 0xffffff, 0xd2d8e2, 0x39424f), nil, "earthrise"},
		{skinFieldNotes, preset("Field notes", 0xefe8d8, 0x1d4f91, 0x1f2328, 0x4f5661, 0xcfc5b0), nil, ""},
		{skinJarvis, preset("Jarvis", 0x05080c, 0x4fd8ff, 0xe6f6ff, 0x8fb4c6, 0x1f3d4d), nil, "jarvis"},
	}
	if len(skinLooks) != len(wantLooks) {
		t.Fatalf("len(skinLooks) = %d, want %d", len(skinLooks), len(wantLooks))
	}

	config.Use(filepath.Join(t.TempDir(), "state.json"))
	old := skinPreview
	t.Cleanup(func() { skinPreview = old })

	skinPreview = skinNone
	if got := skinPack(); got != nil {
		t.Errorf("skinPack() for None = %+v, want nil", got)
	}
	if got := skinBackdropName(); got != "" {
		t.Errorf("skinBackdropName() for None = %q, want empty", got)
	}

	for _, want := range wantLooks {
		look, ok := skinLooks[want.id]
		if !ok {
			t.Errorf("skinLooks[%q] missing", want.id)
			continue
		}
		if look.theme == nil || *look.theme != want.theme {
			t.Errorf("skinLooks[%q].theme = %+v, want %+v", want.id, look.theme, want.theme)
		}
		if look.mono != want.mono {
			t.Errorf("skinLooks[%q].mono = %p, want %p", want.id, look.mono, want.mono)
		}

		skinPreview = want.id
		if p := skinPack(); p == nil || p.ID != want.id {
			t.Errorf("skinPack() for %q = %+v", want.id, p)
		}
		if got := skinBackdropName(); got != want.backdrop {
			t.Errorf("skinBackdropName() for %q = %q, want %q", want.id, got, want.backdrop)
		}
	}
}
