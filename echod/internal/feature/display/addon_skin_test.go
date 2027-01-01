//go:build !dot

package display

import (
	"path/filepath"
	"slices"
	"sync"
	"testing"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// fakeSkinHost is the add-on host as add-on skins read it: the add-ons granted screen.skin and the
// pack of each that has one now.
type fakeSkinHost struct {
	mu     sync.Mutex
	addons []addonhost.SkinAddon
	packs  map[string]addonhost.SkinPacked
}

func (h *fakeSkinHost) SkinAddons() []addonhost.SkinAddon {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.addons)
}

func (h *fakeSkinHost) SkinPack(id string) (addonhost.SkinPacked, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.packs[id]
	return p, ok
}

// useSkinHost puts a fake host in, with config of the test's own and the select's options kept,
// and puts everything back after.
func useSkinHost(t *testing.T) (*fakeSkinHost, *esphome.Select) {
	t.Helper()
	useConfig(t, filepath.Join(t.TempDir(), "state.json"))
	h := &fakeSkinHost{packs: map[string]addonhost.SkinPacked{}}
	sel := skinSelect(func() {})
	old, oldRe := addonSkinHost, turnReconnect
	addonSkinHost = func() skinHost { return h }
	turnReconnect = func() {}
	addonSkin.mu.Lock()
	addonSkin.opts, addonSkin.wake = component.NewOptions(sel), nil
	addonSkin.mu.Unlock()
	t.Cleanup(func() {
		addonSkinHost, turnReconnect = old, oldRe
		addonSkinsNow.Store(nil)
		addonSkin.mu.Lock()
		addonSkin.opts, addonSkin.packs, addonSkin.names = nil, nil, nil
		addonSkin.mu.Unlock()
		_ = config.Set().Screen().Skin("")
	})
	return h, sel
}

// paperSkin is an add-on's pack, parsed as the host parses it; its id is the same as a built-in's,
// which the display keeps apart.
func paperSkin(t *testing.T) *skinpack.Pack {
	t.Helper()
	p, _, err := skinpack.Parse([]byte(`{"skin": 1, "id": "lcars", "name": "Paper",
		"colors": {"ground": "#f6f1e3", "accent": "#1f4fa8", "text": "#1d2430", "dim": "#4a5260", "rules": "#d9d1c4"},
		"font": "inter", "card": {"radius": 20}}`), nil, skinpack.Options{KnownFont: skinKnownFont})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// An installed add-on with screen.skin is a choice after the built-in skins, by its own name until its
// pack comes and by both names after; chosen, the screen wears its pack, and when the pack goes the
// choice stays, by the same name, and the screen wears no skin until it is back.
func TestAddonSkinChoice(t *testing.T) {
	h, sel := useSkinHost(t)
	refreshAddonSkins()
	if !slices.Equal(skinList(), skins) {
		t.Fatal("with no add-on skins the choices are not the built-in ones")
	}

	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.mu.Unlock()
	refreshAddonSkins()
	opts := component.OptionsOf(sel)
	if len(opts) != len(skins)+1 || opts[len(opts)-1] != "Field kit" {
		t.Fatalf("before its pack the add-on is listed by its name: %q", opts)
	}
	if !slices.Equal(opts[:len(skins)], skinOptions()[:len(skins)]) {
		t.Error("the built-in skins moved")
	}

	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	opts = component.OptionsOf(sel)
	if got := opts[len(opts)-1]; got != "Paper (Field kit)" {
		t.Fatalf("with its pack the add-on is listed as %q", got)
	}
	sel.OnCommand("Paper (Field kit)")
	if skin() != "addon:fieldkit" {
		t.Fatalf("chosen, the skin in force is %q", skin())
	}
	p := skinPack()
	if p == nil || p.ID != "addon:fieldkit" || p.Name != "Paper" {
		t.Fatalf("the pack in force: %+v", p)
	}
	if skinPacks[skinLCARS].Name != "LCARS" {
		t.Error("the add-on's pack took the place of the built-in of the same id")
	}
	if th := skinLookOf(skin()).theme; th == nil || th.colors[roleGround] != rgb(0xf6f1e3) {
		t.Errorf("the add-on's look: %+v", th)
	}
	if drawnFont() != "inter" {
		t.Errorf("the add-on's font: %q", drawnFont())
	}
	if sel.Get() != "Paper (Field kit)" {
		t.Errorf("Home Assistant shows %q", sel.Get())
	}

	// The add-on restarts: its pack goes, the choice stays with its name, and nothing is worn.
	h.mu.Lock()
	delete(h.packs, "fieldkit")
	h.mu.Unlock()
	refreshAddonSkins()
	if skin() != "addon:fieldkit" || skinPack() != nil || skinLookOf(skin()).theme != nil {
		t.Errorf("with its pack gone: skin %q, pack %v", skin(), skinPack())
	}
	if opts := component.OptionsOf(sel); opts[len(opts)-1] != "Paper (Field kit)" {
		t.Errorf("the label changed while the add-on restarts: %q", opts[len(opts)-1])
	}

	// Removed: the choice goes, and the saved value reads as None.
	h.mu.Lock()
	h.addons = nil
	h.mu.Unlock()
	refreshAddonSkins()
	if skin() != skinNone || len(skinList()) != len(skins) {
		t.Errorf("removed, the skin in force is %q among %d", skin(), len(skinList()))
	}
}

// A pack given again at a new generation is the one worn; at the same generation the one kept is
// used, so the picture caches keep theirs.
func TestAddonSkinNewPack(t *testing.T) {
	h, _ := useSkinHost(t)
	first := paperSkin(t)
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: first, Gen: 1}
	refreshAddonSkins()
	_ = config.Set().Screen().Skin("addon:fieldkit")
	kept := skinPack()
	refreshAddonSkins()
	if skinPack() != kept {
		t.Error("the same generation made a new pack")
	}
	second := paperSkin(t)
	second.Colors.Ground = 0xfffaf0
	h.mu.Lock()
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: second, Gen: 2}
	h.mu.Unlock()
	refreshAddonSkins()
	if p := skinPack(); p == kept || p.Colors.Ground != 0xfffaf0 {
		t.Errorf("a new generation was not worn: %+v", p)
	}
}

// An add-on named as a built-in skin, or as another add-on's skin, is told apart by its id, so
// choosing it chooses it.
func TestAddonSkinLabelsAreTheirOwn(t *testing.T) {
	h, sel := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fakelcars", Name: skins[1].label}, {ID: "fakelcars2", Name: skins[1].label}}
	h.mu.Unlock()
	refreshAddonSkins()
	opts := component.OptionsOf(sel)
	n := len(opts)
	want1, want2 := skins[1].label+" [fakelcars]", skins[1].label+" [fakelcars2]"
	if opts[n-2] != want1 || opts[n-1] != want2 {
		t.Fatalf("the two add-ons are listed as %q, %q", opts[n-2], opts[n-1])
	}
	sel.OnCommand(want2)
	if skin() != "addon:fakelcars2" {
		t.Errorf("chosen, the skin in force is %q", skin())
	}
}

// An add-on removed takes its pack with it: nothing of it is kept.
func TestAddonSkinRemovedIsLetGo(t *testing.T) {
	h, _ := useSkinHost(t)
	h.mu.Lock()
	h.addons = []addonhost.SkinAddon{{ID: "fieldkit", Name: "Field kit"}}
	h.packs["fieldkit"] = addonhost.SkinPacked{Pack: paperSkin(t), Gen: 1}
	h.mu.Unlock()
	refreshAddonSkins()
	h.mu.Lock()
	h.addons = nil
	h.mu.Unlock()
	refreshAddonSkins()
	addonSkin.mu.Lock()
	defer addonSkin.mu.Unlock()
	if len(addonSkin.packs) != 0 || len(addonSkin.names) != 0 {
		t.Errorf("a removed add-on's skin is kept: %d packs, %d names", len(addonSkin.packs), len(addonSkin.names))
	}
}
