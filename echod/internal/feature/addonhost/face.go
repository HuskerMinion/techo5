package addonhost

import (
	"slices"
	"strings"
	"sync"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// Home faces (face1): installed add-ons granted screen.face that Clock style offers beside the
// built-in styles, and reporting whether the chosen face is on the screen now (face.status and
// face.state).

// FacesChanged fires when the installed add-ons may have changed (loaded, installed, updated or
// removed), so the Clock style select offers the new list without waiting for a draw.
var FacesChanged hook.Hook[struct{}]

// faceRelistOnce listens for relists once, whichever caller watches faces first.
var faceRelistOnce sync.Once

// WatchFaces subscribes FacesChanged to add-on relists (install, update, removal, or grant change).
func (h *Host) WatchFaces() {
	faceRelistOnce.Do(func() { component.Relist.Listen(func(struct{}) { FacesChanged.Emit(struct{}{}) }) })
}

// Loaded is called by the add-on supervisor once it has finished reading installed add-ons from
// disk, so the display knows the face list is complete and may reset a removed add-on's Clock style.
func (h *Host) Loaded() { FacesChanged.Emit(struct{}{}) }

// FacesLoaded reports whether the add-on supervisor has finished reading installed add-ons from
// disk. Before it is true, a saved "addon:<id>" Clock style must not be reset to Classic.
func (h *Host) FacesLoaded() bool {
	if h.loaded == nil {
		return true
	}
	return h.loaded()
}

// SetFaceState tells open add-ons granted screen.face which add-on is chosen as the home screen
// ("" for none), whether its face is shown now, and why (addonapi.FaceReason*).
func (h *Host) SetFaceState(chosenID string, shown bool, reason string) {
	h.srv.SetFaceState(chosenID, shown, reason)
}

// FaceAddon is an installed add-on granted screen.face: a choice at the end of Clock style, by the
// add-on's id, the name its listing gives it, and whether addon.json asks for the device's small
// time overlay ("face": {"time": true}).
type FaceAddon struct {
	ID        string
	Name      string
	ShowTime  bool
	OwnTimers bool
	OwnMusic  bool
}

// FaceAddons is the installed add-ons granted screen.face, sorted by lower-cased name with the id
// breaking ties so two same-name add-ons stay in one order across refreshes. They stay listed while
// installed, whether running or not, so the owner's choice survives restarts.
func (h *Host) FaceAddons() []FaceAddon {
	names := h.names()
	var out []FaceAddon
	for _, g := range h.grants() {
		if !slices.Contains(g.Capabilities(), addonapi.CapScreenFace) {
			continue
		}
		name := strings.TrimSpace(addonapi.StripHidden(names[g.ID]))
		if name == "" {
			name = g.ID
		}
		showTime := g.Man.Face != nil && g.Man.Face.Time
		out = append(out, FaceAddon{ID: g.ID, Name: name, ShowTime: showTime,
			OwnTimers: g.Man.Face != nil && g.Man.Face.Timers && slices.Contains(g.Capabilities(), addonapi.CapAlarmsRead),
			OwnMusic:  g.Man.Face != nil && g.Man.Face.Music})
	}
	slices.SortFunc(out, func(a, b FaceAddon) int {
		if c := strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}
