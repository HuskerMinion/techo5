package addonhost

import (
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// Skins from add-ons (skin1): the display's side, given as it starts (SetSkin), and what it reads.

// SkinSink is the display's side of add-on skins.
type SkinSink = serve.Skin

// SkinPacked is an add-on's parsed skin pack, as the display reads it.
type SkinPacked = serve.SkinPacked

// SetSkin gives the host the display's side of add-on skins, which the display does as it starts;
// until it has, and on a device without a screen, the skin ops answer unavailable.
func (h *Host) SetSkin(k SkinSink) {
	if k != nil && !hasScreen() {
		slog.Warn("addonhost: a skin screen was given to a device without one; add-ons are refused it")
		k = nil
	}
	h.srv.SetSkin(k)
	skinRelistOnce.Do(func() { component.Relist.Listen(func(struct{}) { SkinsChanged.Emit(struct{}{}) }) })
}

// SkinsChanged fires when the installed add-ons may have changed (loaded, installed, updated or
// removed), so the Screen skin select offers the new list without waiting for a draw.
var SkinsChanged hook.Hook[struct{}]

// skinRelistOnce listens for relists once, whichever host is given a screen first.
var skinRelistOnce sync.Once

// SkinPack is the add-on's parsed skin pack, and whether it has one now.
func (h *Host) SkinPack(id string) (SkinPacked, bool) { return h.srv.SkinPack(id) }

// SkinAddon is an installed add-on granted screen.skin: a choice on the Screen skin select, by the
// add-on's id and the name its listing gives it.
type SkinAddon struct {
	ID   string
	Name string
}

// SkinAddons is the installed add-ons granted screen.skin, sorted by lower-cased name with the id
// breaking ties so two same-name add-ons stay in one order across refreshes. They stay listed while
// installed, whether running or not, so the owner's choice stays while one restarts.
func (h *Host) SkinAddons() []SkinAddon {
	names := h.names()
	var out []SkinAddon
	for _, g := range h.grants() {
		if !slices.Contains(g.Capabilities(), addonapi.CapScreenSkin) {
			continue
		}
		name := strings.TrimSpace(addonapi.StripHidden(names[g.ID]))
		if name == "" {
			name = g.ID
		}
		out = append(out, SkinAddon{ID: g.ID, Name: name})
	}
	slices.SortFunc(out, func(a, b SkinAddon) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}
