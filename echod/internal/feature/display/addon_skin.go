//go:build !dot

package display

import (
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addonhost"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/lib/skinpack"
)

// Skins from add-ons (skin1, pkg/addonapi/skin.go): an installed add-on granted screen.skin is a choice
// on the Screen skin select, after the built-in skins, by its pack's name and its own, "Paper (Field
// kit)", or by its own name alone until its pack has come. Its pack comes from the add-on host, parsed
// and checked there; the display makes its look as it makes a built-in's (packLook) and draws it as it
// draws one. Without its pack (the add-on stopped, restarting) the choice stays chosen and the screen
// wears no skin until the pack is back.

// addonSkinPrefix starts a skin value that is an add-on's: "addon:<id>". Built-in ids are lowercase
// letters and digits, so none has it.
const addonSkinPrefix = "addon:"

// skinHost is the part of addonhost.Host add-on skins read.
type skinHost interface {
	SkinAddons() []addonhost.SkinAddon
	SkinPack(id string) (addonhost.SkinPacked, bool)
}

// addonSkinHost is the device's add-on host, or nil where add-ons do not run; a variable for tests.
var addonSkinHost = func() skinHost {
	if !addons.Here {
		return nil
	}
	return addonhost.Get()
}

// addonSkinTable is the skins with the add-ons' after the built-in ones: every choice, and the
// add-ons' looks and packs by value. Made again whenever an add-on skin comes, changes or goes, and
// read without a lock on the draw path.
type addonSkinTable struct {
	all   []skinChoice
	looks map[string]skinLook
	packs map[string]*skinpack.Pack
}

// addonSkinsNow is the table in force; nil until an add-on skin is installed, when skins alone are
// the choices.
var addonSkinsNow atomic.Pointer[addonSkinTable]

// addonSkin is the state the table is made from, under mu.
var addonSkin struct {
	mu    sync.Mutex
	wake  func()
	opts  *component.Options // the Screen skin select's options
	packs map[string]addonSkinPack
	// names is each add-on's pack name as its first pack gave it, for its label: kept while the
	// add-on restarts, and not taken again from a later pack, so an add-on renaming its pack cannot
	// change the list (which has Home Assistant connect again) as often as it likes.
	names map[string]string
}

// addonSkinPack is an add-on's pack as the display keeps it: renamed to its skin value so the
// picture caches keep it apart from a built-in of the same id, and the generation it came at.
type addonSkinPack struct {
	gen  uint64
	pack *skinpack.Pack
}

// skinList is every skin choice: the built-in skins, then the add-ons'.
func skinList() []skinChoice {
	if t := addonSkinsNow.Load(); t != nil {
		return t.all
	}
	return skins
}

// skinLookOf is the look of the skin with value id, built-in or an add-on's; the zero look (None)
// for one that has none now.
func skinLookOf(id string) skinLook {
	if strings.HasPrefix(id, addonSkinPrefix) {
		if t := addonSkinsNow.Load(); t != nil {
			return t.looks[id]
		}
		return skinLook{}
	}
	return skinLooks[id]
}

// skinPackOf is the pack of the skin with value id, or nil.
func skinPackOf(id string) *skinpack.Pack {
	if strings.HasPrefix(id, addonSkinPrefix) {
		if t := addonSkinsNow.Load(); t != nil {
			return t.packs[id]
		}
		return nil
	}
	return skinPacks[id]
}

// addonSkinSink is the display as the add-on host's skin side (addonhost.SkinSink).
type addonSkinSink struct{}

// SkinChanged makes the table again with the add-on's pack as it is now, and draws.
func (addonSkinSink) SkinChanged(string) { go refreshAddonSkins() }

// SkinFont is whether a pack may draw in name: a font of the device's, as for a built-in skin.
func (addonSkinSink) SkinFont(name string) bool { return skinKnownFont(name) }

// addonSkinStart gives the add-on host the skin side, as the display opens, with the Screen skin
// select's options to keep.
func (d *Display) addonSkinStart(opts *component.Options) {
	addonSkin.mu.Lock()
	addonSkin.wake, addonSkin.opts = d.wake, opts
	addonSkin.mu.Unlock()
	if !addons.Here {
		return
	}
	addonhost.Get().SetSkin(addonSkinSink{})
	addonSkinsListen.Do(func() {
		addonhost.SkinsChanged.Listen(func(struct{}) { go refreshAddonSkins() })
	})
	// Add-ons may have loaded before the select was handed over here: bring it up to date now.
	refreshAddonSkins()
}

// addonSkinsListen listens for add-on list changes once, however often a display opens.
var addonSkinsListen sync.Once

// refreshMu orders the tables made: each is made from the host as it is when made, so two racing
// cannot leave the older one in force.
var refreshMu sync.Mutex

// refreshAddonSkins makes the skin table from the installed add-ons and their packs now, offers the
// select the new list, and draws.
func refreshAddonSkins() {
	h := addonSkinHost()
	if h == nil {
		return
	}
	refreshMu.Lock()
	defer refreshMu.Unlock()
	list := h.SkinAddons()
	addonSkin.mu.Lock()
	if addonSkin.packs == nil {
		addonSkin.packs, addonSkin.names = map[string]addonSkinPack{}, map[string]string{}
	}
	t := &addonSkinTable{
		all:   append(make([]skinChoice, 0, len(skins)+len(list)), skins...),
		looks: map[string]skinLook{},
		packs: map[string]*skinpack.Pack{},
	}
	changed := false // a pack came, changed or went: what was kept for the old one is let go
	taken := make(map[string]bool, len(t.all)+len(list))
	for _, c := range t.all {
		taken[c.label] = true
	}
	for _, a := range list {
		value := addonSkinPrefix + a.ID
		c := skinChoice{label: a.Name, value: value}
		if sp, ok := h.SkinPack(a.ID); ok {
			kept := addonSkin.packs[a.ID]
			if kept.pack == nil || kept.gen != sp.Gen {
				p := *sp.Pack
				p.ID = value
				kept = addonSkinPack{gen: sp.Gen, pack: &p}
				addonSkin.packs[a.ID] = kept
				changed = true
			}
			t.packs[value] = kept.pack
			t.looks[value] = packLook(kept.pack)
			c.font = kept.pack.Font
			if _, named := addonSkin.names[a.ID]; !named {
				addonSkin.names[a.ID] = kept.pack.Name
			}
		} else if _, had := addonSkin.packs[a.ID]; had {
			delete(addonSkin.packs, a.ID)
			changed = true
		}
		// The pack's name stays in the label while the add-on restarts, so the list does not change.
		if n := addonSkin.names[a.ID]; n != "" && n != a.Name {
			c.label = n + " (" + a.Name + ")"
		}
		// A built-in skin's name, or another add-on's: the select tells them apart by label.
		for base, n := c.label, 2; taken[c.label]; n++ {
			c.label = base + " [" + a.ID + "]"
			if taken[c.label] {
				c.label = fmt.Sprintf("%s [%s %d]", base, a.ID, n)
			}
		}
		taken[c.label] = true
		t.all = append(t.all, c)
	}
	// An add-on removed takes its pack, and its pictures, with it.
	gone := func(id string) bool {
		return !slices.ContainsFunc(list, func(a addonhost.SkinAddon) bool { return a.ID == id })
	}
	for id := range addonSkin.names {
		if gone(id) {
			delete(addonSkin.names, id)
		}
	}
	for id := range addonSkin.packs {
		if gone(id) {
			delete(addonSkin.packs, id)
			changed = true
		}
	}
	wake, opts := addonSkin.wake, addonSkin.opts
	addonSkin.mu.Unlock()
	if len(list) == 0 && addonSkinsNow.Load() == nil {
		return
	}
	addonSkinsNow.Store(t)
	if changed {
		skinKeptDrop() // the old pack's frost and pictures, and with them the pack itself
	}
	if opts != nil {
		labels := make([]string, len(t.all))
		for i, c := range t.all {
			labels[i] = c.label
		}
		relist := opts.Set(labels)
		if sel := opts.Select(); sel != nil {
			sel.Set(t.all[skinIndexIn(t.all)].label)
		}
		if relist {
			slog.Info("display: the skins on offer changed", "addons", len(list))
			// Home Assistant reads a select's options only as it connects: have it read them again
			// at the next quiet moment, as the Turn screen select does.
			turnReconnect()
		}
	}
	if wake != nil {
		wake()
	}
}
