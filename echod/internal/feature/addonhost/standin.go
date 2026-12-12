package addonhost

import (
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Stand-in pages (standin1): installed add-ons granted screen.standin that a page's select offers
// beside the device's own (Weather page: TECHO5, or the add-on), and page.show and page.hide for the
// one chosen.

// StandInsChanged fires when the installed add-ons may have changed (loaded, installed, updated or
// removed), so the Weather page select offers the new list, and comes or goes, without waiting for a
// draw.
var StandInsChanged hook.Hook[struct{}]

// standInRelistOnce listens for relists once, whichever caller watches stand-ins first.
var standInRelistOnce sync.Once

// WatchStandIns subscribes StandInsChanged to add-on relists (install, update, removal, or grant
// change), and to the supervisor finishing loading from disk.
func (h *Host) WatchStandIns() {
	standInRelistOnce.Do(func() {
		component.Relist.Listen(func(struct{}) { StandInsChanged.Emit(struct{}{}) })
		FacesChanged.Listen(func(struct{}) { StandInsChanged.Emit(struct{}{}) })
	})
}

// StandInAddon is an installed add-on granted screen.standin: a choice on the select of each page it
// stands in for, by the add-on's id and the name its listing gives it.
type StandInAddon struct {
	ID    string
	Name  string
	Pages []string
}

// StandInAddons is the installed add-ons granted screen.standin that stand in for page, sorted by
// lower-cased name with the id breaking ties, as FaceAddons is. They stay listed while installed,
// whether running or not, so the owner's choice survives restarts.
func (h *Host) StandInAddons(page string) []StandInAddon {
	names := h.names()
	var out []StandInAddon
	for _, g := range h.grants() {
		if !slices.Contains(g.Capabilities(), addonapi.CapScreenStandIn) || !slices.Contains(g.Man.StandsIn, page) {
			continue
		}
		name := strings.TrimSpace(addonapi.StripHidden(names[g.ID]))
		if name == "" {
			name = g.ID
		}
		out = append(out, StandInAddon{ID: g.ID, Name: name, Pages: slices.Clone(g.Man.StandsIn)})
	}
	slices.SortFunc(out, func(a, b StandInAddon) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

// ShowStandIn sends page.show to add-on id, and says whether it was told (it is connected and stands
// in for the page); when it was not, the display puts its own page up.
func (h *Host) ShowStandIn(id string, ev addonapi.PageShow) bool { return h.srv.ShowStandIn(id, ev) }

// HideStandIn sends page.hide to add-on id.
func (h *Host) HideStandIn(id, page string) { h.srv.HideStandIn(id, page) }
