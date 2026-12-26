//go:build !dot

package display

import (
	"bytes"
	"image"
	"image/png"
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// An add-on renaming its pack keeps its label: the list Home Assistant reads stays the same, so it is
// not made to connect again for each new name.
func TestAddonSkinLabelKeepsTheFirstPackName(t *testing.T) {
	h, sel := useSkinHost(t)
	reconnects := 0
	turnReconnect = func() { reconnects++ }
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	before := reconnects
	for gen := uint64(2); gen < 6; gen++ {
		p := paperSkin(t)
		p.Name = "Paper " + string(rune('A'+gen))
		h.mu.Lock()
		h.packs["fieldkit"] = addonhost.SkinPacked{Pack: p, Gen: gen}
		h.mu.Unlock()
		refreshAddonSkins()
	}
	opts := component.OptionsOf(sel)
	if got := opts[len(opts)-1]; got != "Paper (Field kit)" {
		t.Errorf("renamed packs relabeled the add-on: %q", got)
	}
	if reconnects != before {
		t.Errorf("renamed packs had Home Assistant connect again %d times", reconnects-before)
	}
}

// Home Assistant's choice is found and saved from one reading of the list: a label that is not on it
// saves nothing.
func TestSkinSelectSavesByName(t *testing.T) {
	h, sel := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.mu.Unlock()
	refreshAddonSkins()
	sel.OnCommand("Field kit")
	if got := config.Get().Screen.Skin; got != "addon:fieldkit" {
		t.Fatalf("chosen by name, the saved skin is %q", got)
	}
	sel.OnCommand("Gone (Elsewhere)")
	if got := config.Get().Screen.Skin; got != "addon:fieldkit" {
		t.Errorf("a label not on offer saved %q", got)
	}
	if !setSkinNamed(nil, skins[1].label) || config.Get().Screen.Skin != skins[1].value {
		t.Errorf("setSkinNamed(%q) saved %q", skins[1].label, config.Get().Screen.Skin)
	}
}

// The settings sheet's list names None in the screen's language, and a tap on that word is None (#1229).
func TestSkinNoneIsPickedInAnyLanguage(t *testing.T) {
	useSkinHost(t)
	t.Cleanup(func() { _ = config.Set().Screen().Language("") })
	d := &Display{}
	for _, lang := range []string{"", "nl", "de", "fr"} {
		if err := config.Set().Screen().Language(lang); err != nil {
			t.Fatal(err)
		}
		if err := config.Set().Screen().Skin(skins[1].value); err != nil {
			t.Fatal(err)
		}
		p, ok := pickerFor("skin", sheetView{})
		if !ok || len(p.opts) == 0 {
			t.Fatal("no list of skins")
		}
		if lang == "nl" && p.opts[0] == "None" {
			t.Fatal("the list is not in the screen's language, so this shows nothing")
		}
		d.tapOption("skin", "Skin", 0, p.opts[0])
		if got := config.Get().Screen.Skin; got != skinNone {
			t.Errorf("%q: %q tapped, the skin is %q", lang, p.opts[0], got)
		}
	}
}

// The E-ink filter of an add-on's pack is named only while the pack carries it, so the panel lays it
// on when the pack comes after the first frame and takes it off when the pack goes or drops it.
func TestAddonSkinFilterFollowsItsPack(t *testing.T) {
	h, _ := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.mu.Unlock()
	refreshAddonSkins()
	_ = config.Set().Screen().Skin("addon:fieldkit")
	if name, f := skinFilterOn(64, 32); name != "" || f != nil {
		t.Fatalf("with no pack the filter is %q", name)
	}
	eink := paperSkin(t)
	eink.Filter = "eink"
	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: eink, Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	if name, f := skinFilterOn(64, 32); name != "addon:fieldkit" || f == nil {
		t.Fatalf("the pack's E-ink filter: %q", name)
	}
	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 2}
	h.mu.Unlock()
	refreshAddonSkins()
	if name, f := skinFilterOn(64, 32); name != "" || f != nil {
		t.Errorf("a pack without the filter left %q on", name)
	}
}

// pictured is a pack with a background picture and a card texture of its own bytes.
func pictured(t *testing.T, name string) *skinpack.Pack {
	t.Helper()
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for i := range img.Pix {
		img.Pix[i] = 0xf0
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatal(err)
	}
	p := paperSkin(t)
	p.ID, p.Name = name, name
	p.Files = map[string][]byte{name + ".png": buf.Bytes()}
	p.Background = skinpack.Background{Kind: "image", Image: name + ".png"}
	p.Card.Fill, p.Card.Texture = "texture", name+".png"
	return p
}

// Only the last pack's pictures are kept: an add-on sending packs that differ each time does not
// keep one set of pictures, and one pack, for each; and changing the pack in force lets the kept
// frost and pictures go.
func TestSkinPicturesKeepOnePack(t *testing.T) {
	t.Cleanup(skinKeptDrop)
	var last *skinpack.Pack
	for _, n := range []string{"one", "two", "three"} {
		last = pictured(t, n)
		if skinBgImage(last, 64, 32) == nil || cardTexture(last) == nil {
			t.Fatalf("pack %s drew no pictures", n)
		}
	}
	if skinBgImages.last.pack != last || cardTextures.last.pack != last {
		t.Error("the pictures kept are not the last pack's")
	}

	h, _ := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	frostMu.Lock()
	frostLast = &frostKept{}
	frostMu.Unlock()
	_ = skinBgImage(last, 64, 32)
	refreshAddonSkins() // the same generation: nothing changed
	frostMu.Lock()
	kept := frostLast != nil
	frostMu.Unlock()
	if !kept {
		t.Error("an unchanged pack let the frost go")
	}
	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 2}
	h.mu.Unlock()
	refreshAddonSkins()
	frostMu.Lock()
	kept = frostLast != nil
	frostMu.Unlock()
	if kept || skinBgImages.last.pack != nil {
		t.Error("a new pack kept the old one's frost or pictures")
	}
}

// A skin chosen on the settings sheet is the one whose words were tapped: an add-on's skin going
// between the frame and the tap moves the next one into its place, which is not chosen.
func TestSheetChoosesTheSkinTapped(t *testing.T) {
	h, _ := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "first", Name: "First"}, {ID: "second", Name: "Second"}}
	h.mu.Unlock()
	refreshAddonSkins()
	list := skinList()
	at := len(list) - 2 // "First", as drawn
	drawn := list[at].label
	h.mu.Lock()
	h.addons = h.addons[1:] // First goes before the tap: Second is at its place now
	h.mu.Unlock()
	refreshAddonSkins()
	d := &Display{}
	d.tapOption("skin", "Skin", at, drawn)
	if got := config.Get().Screen.Skin; got == "addon:second" {
		t.Fatalf("the tap on %q chose its neighbor", drawn)
	}
	d.tapOption("skin", "Skin", at, "Second")
	if got := config.Get().Screen.Skin; got != "addon:second" {
		t.Errorf("the tap on Second saved %q", got)
	}
}
