//go:build !dot && !spot

package display

import (
	"image"
	"path/filepath"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// RenderSkinPack draws the four preview views at the requested Show size, wears the pack's ground
// color on the classic clock when background kind is color with no backdrop, refuses spot and
// unknown screens, and leaves addonSkinsNow and skinPreview restored after it returns.
func TestRenderSkinPack(t *testing.T) {
	config.Use(filepath.Join(t.TempDir(), "state.json"))

	pack, warnings, err := skinpack.Parse([]byte(`{
		"skin": 1,
		"id": "paper",
		"name": "Paper",
		"colors": {
			"ground": "#f6f1e3",
			"accent": "#1f4fa8",
			"text": "#1d2430",
			"dim": "#4a5260",
			"rules": "#d9d1c4"
		},
		"font": "inter",
		"clock": { "backdrop": "none" },
		"card": { "radius": 10 },
		"background": { "kind": "color" }
	}`), nil, skinpack.Options{KnownFont: SkinFontKnown})
	if err != nil {
		t.Fatalf("parse pack: %v", err)
	}
	if len(warnings) > 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	// Put a prior table and preview value in place to verify RenderSkinPack restores both exactly.
	priorTable := &addonSkinTable{
		all:   skins,
		looks: map[string]skinLook{},
		packs: map[string]*skinpack.Pack{},
	}
	origTable := addonSkinsNow.Swap(priorTable)
	origPreview := skinPreview
	skinPreview = skinFieldNotes
	applyTheme(current())
	t.Cleanup(func() {
		addonSkinsNow.Store(origTable)
		skinPreview = origPreview
		applyTheme(current())
	})

	views := []string{"clock", "dashboard", "settings", "drawer"}
	for _, screen := range []string{"show5", "show8"} {
		want := AddonScreens[screen]
		imgs, err := RenderSkinPack(screen, pack)
		if err != nil {
			t.Fatalf("RenderSkinPack(%q): %v", screen, err)
		}
		if len(imgs) != len(views) {
			t.Fatalf("RenderSkinPack(%q) returned %d views, want %d", screen, len(imgs), len(views))
		}
		for _, v := range views {
			img, ok := imgs[v]
			if !ok || img == nil {
				t.Fatalf("RenderSkinPack(%q) missing view %q", screen, v)
			}
			if got := img.Bounds(); got != image.Rect(0, 0, want.X, want.Y) {
				t.Errorf("RenderSkinPack(%q)[%q] bounds = %v, want %v", screen, v, got, image.Rect(0, 0, want.X, want.Y))
			}
		}
		if got, wantCol := imgs["clock"].RGBAAt(4, 4), rgb(pack.Colors.Ground); got != wantCol {
			t.Errorf("RenderSkinPack(%q) clock corner pixel = %v, want pack ground %v", screen, got, wantCol)
		}
		if addonSkinsNow.Load() != priorTable {
			t.Errorf("RenderSkinPack(%q) did not restore addonSkinsNow", screen)
		}
		if skinPreview != skinFieldNotes {
			t.Errorf("RenderSkinPack(%q) left skinPreview = %q, want %q", screen, skinPreview, skinFieldNotes)
		}
	}

	if _, err := RenderSkinPack("spot", pack); err == nil {
		t.Error("RenderSkinPack(\"spot\") succeeded, want error")
	}
	if _, err := RenderSkinPack("unknown", pack); err == nil {
		t.Error("RenderSkinPack(\"unknown\") succeeded, want error")
	}
	if _, err := RenderSkinPack("show8", nil); err == nil {
		t.Error("RenderSkinPack(\"show8\", nil) succeeded, want error")
	}
}
