package addonhost

import (
	"log/slog"
	"strings"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/buttons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/speaker"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi/serve"
)

// The add-on screen (stage 2, "screen1"), the device's half: the display gives the host its side
// (SetScreen), is told when an add-on's page or card changes and when one asks for its page, reads the
// scene to draw it, and tells the host what the owner did. The scenes themselves are kept, checked and
// merged by the server (pkg/addonapi/serve), in RAM only, under the add-on whose uid they came from, and
// go with its last connection, when it stops and when it is removed. Nothing about them is written.

// ScreenSink is what the display implements: see serve.Screen. Each call says only that something may
// have changed, and must return at once.
type ScreenSink = serve.Screen

// Scene is an add-on's page or card as the display draws it; see serve.Scene.
type Scene = serve.Scene

// NopScreen draws nothing: for a build whose display has no add-on screen yet.
type NopScreen = serve.NopScreen

// hasScreen is whether this build's device has a screen an add-on could show on: a Dot has none, so
// its screen ops are refused (unavailable) whatever is set, and the catalog keeps a version with the
// screen capability from naming the Dot at all.
func hasScreen() bool { return addons.Family() != "dot" }

// isSkylight reports whether this device is the Skylight Calendar 15; a variable for tests across build tags.
var isSkylight = layout.Skylight

// canHoldScreen is whether this device allows an add-on to hold the screen on its page (screen.hold):
// every screen device with both volume buttons, never a Dot, and never the Skylight Calendar 15. The
// Skylight's two volume keys are adc-keys on one ADC channel (a resistor ladder), and Linux adc-keys
// reports only the one key nearest the voltage read, so both are never down together and the
// both-buttons release could not fire if Home Assistant is down while the setup page is off.
func canHoldScreen() bool { return hasScreen() && !isSkylight() }

// screenCaps strips screen.hold on a device that cannot release a held screen from its buttons.
func screenCaps(caps []string) []string {
	if canHoldScreen() {
		return caps
	}
	var out []string
	for _, c := range caps {
		if c != addonapi.CapScreenHold {
			out = append(out, c)
		}
	}
	return out
}

// SetScreen gives the host the display's side of the add-on screen, which the display does as it
// starts; until it has, and on a device without a screen, the screen's ops answer unavailable.
func (h *Host) SetScreen(sc ScreenSink) {
	if sc != nil && !hasScreen() {
		slog.Warn("addonhost: a screen was given to a device without one; add-ons are refused it")
		sc = nil
	}
	h.srv.SetScreen(sc)
}

// ScreenTile is a tile under the Add-ons tab: a running add-on granted the screen, by its id, the name
// its listing gives it, which the page's name bar shows too, and the icon its catalog entry gives it
// (catalog.Version.Icon), its mark beside the name; "" for none, when the mark is its initials. The icon
// is the catalog reviewer's: nothing the add-on sends sets or changes it.
type ScreenTile struct {
	ID   string
	Name string
	Icon string
	// NoDrawer leaves the tile out of the drawer's Add-ons tab ("drawer": false); the add-on's page still
	// opens when it brings it up, and its name and mark are still the page's.
	NoDrawer bool
	// Full draws its page on the whole screen, without the name bar (screen.full): the way out is a ×
	// over the scene in a corner, and a swipe down from the top edge.
	Full bool
}

// ScreenTiles is every running add-on with a page, by id: there while it runs, gone when it stops. The
// Add-ons tab shows those not out of the drawer (NoDrawer).
func (h *Host) ScreenTiles() []ScreenTile {
	names, icons, hidden := h.names(), h.icons(), h.noDrawer()
	var out []ScreenTile
	for _, id := range h.srv.Screens() {
		// The catalog's name, drawn on the screen: whatever mkcatalog let through, nothing in it that
		// hides or reorders the words around it.
		name := strings.TrimSpace(addonapi.StripHidden(names[id]))
		if name == "" {
			name = id
		}
		g, _ := h.srv.Grant(id)
		out = append(out, ScreenTile{ID: id, Name: name, Icon: icons[id], NoDrawer: hidden[id], Full: g.Has(addonapi.CapScreenFull)})
	}
	return out
}

// Scene is the add-on's page or card (addonapi.OnPage, addonapi.OnCard) to draw, and whether it has
// one.
func (h *Host) Scene(id, on string) (Scene, bool) { return h.srv.Scene(id, on) }

// Shown tells the add-on its page or card came into view or went out of it. The display marks it
// hidden whenever a screen the device reserves (the PIN pad, the settings, a question, a ring, a call,
// the camera, first-run) covers it, so no touch reaches an add-on then.
func (h *Host) Shown(id, on string, shown bool) { h.srv.Shown(id, on, shown) }

// Touch is a tap on one of the add-on's buttons or chips in view, by its id, as found in the layout of
// the scene's revision rev (Scene.Rev): false when it is not one, or when the block changed since.
func (h *Host) Touch(id, on, block string, rev uint64) bool { return h.srv.Touch(id, on, block, rev) }

// Change is a tap that changed one of the add-on's steppers (value a float64) or toggles (a bool) in view,
// as found in the layout of revision rev: false when it is not one, or it changed since.
func (h *Host) Change(id, on, block string, rev uint64, value any) bool {
	return h.srv.Change(id, on, block, rev, value)
}

// Swipe is a swipe left or right (addonapi.SwipeLeft, SwipeRight) across the add-on's page in view.
func (h *Host) Swipe(id, direction string) bool { return h.srv.Swipe(id, direction) }

// Back is the back gesture on the add-on's page in view.
func (h *Host) Back(id string) bool { return h.srv.Back(id) }

// Left is the owner putting the add-on's page away by the name bar's way out: the add-on may not bring
// it straight back on what an earlier tap allowed.
func (h *Host) Left(id string) { h.srv.Left(id) }

// DismissCard is the owner swiping the add-on's card away.
func (h *Host) DismissCard(id string) { h.srv.DismissCard(id) }

// Asked is a tap on the add-on's tile or its card: a person asking something of it, after which it may
// bring its page up for a moment (screen.open). Its commands and the taps on its blocks count already.
func (h *Host) Asked(id string) { h.srv.Asked(id) }

// Image is the bytes an image block of the add-on's shows and a key naming them, for the display to
// decode and scale off its draw path; false while there are none yet (an address being fetched, a name
// not put). See serve.Server.Image.
func (h *Host) Image(id string, b *addonapi.Block) ([]byte, string, bool) { return h.srv.Image(id, b) }

// Holding is the id of the add-on holding the screen on its page now, or "" when none does.
func (h *Host) Holding() string { return h.srv.Holding() }

// ReleaseScreen ends an add-on's hold on the screen or its direct panel lease and puts its page away,
// without stopping the add-on: id "" ends whichever add-on holds the screen or panel; otherwise id's
// hold or panel lease is ended when id holds it. It answers the id whose hold ended, or "".
func (h *Host) ReleaseScreen(id string) string {
	if got := h.srv.ReleasePanel(id, addonapi.PanelReasonDevice); got != "" {
		_ = h.srv.ReleaseScreen(id)
		return got
	}
	return h.srv.ReleaseScreen(id)
}

// volumeReleaseHold is how long Volume Up and Volume Down must be held together to end an add-on's
// hold on the screen. Every Echo with a screen and the ThinkSmart View (gpio-keys Volume Up and
// pm8941_resin Volume Down, with a mute slide switch rather than a holdable mute button) have both
// keys. The Skylight Calendar 15's keys share one ADC channel and are never reported down together,
// so it is refused screen.hold. Holding a single key does not end the hold.
const volumeReleaseHold = 5 * time.Second

// Variables for tests of the volume-buttons escape.
var (
	volumePressed = func(n buttons.Name) (bool, time.Time) { return buttons.Get().Pressed(n) }
	buttonNow     = time.Now
	buttonChime   = func() { speaker.Sound().Chime(speaker.ButtonSound()) }
)

// buttonEvent maps a short tap of Action to Back while an add-on owns the panel, and watches Volume
// Up and Volume Down (both of which emit Repeat every 200 ms while held) to end an active screen hold
// or panel lease once both have been down together for volumeReleaseHold.
func (h *Host) buttonEvent(e buttons.Event) {
	if e.Name == buttons.Action && e.Kind == buttons.Tap {
		if id := h.PanelOwner(); id != "" {
			h.srv.PanelKey(id, addonapi.PanelKeyBack)
		}
		return
	}
	if e.Name != buttons.VolumeUp && e.Name != buttons.VolumeDown {
		return
	}
	if h.Occupying() == "" {
		return
	}
	up, upAt := volumePressed(buttons.VolumeUp)
	down, downAt := volumePressed(buttons.VolumeDown)
	if !up || !down {
		return
	}
	since := upAt
	if downAt.After(since) {
		since = downAt
	}
	if buttonNow().Sub(since) < volumeReleaseHold {
		return
	}
	h.mu.Lock()
	already := h.releasedCombo.Equal(since)
	if !already {
		h.releasedCombo = since
	}
	h.mu.Unlock()
	if already {
		return
	}
	id := h.srv.ReleasePanel("", addonapi.PanelReasonButtons)
	if id == "" {
		id = h.srv.ReleaseScreen("")
	} else {
		_ = h.srv.ReleaseScreen(id)
	}
	if id != "" {
		slog.Info("addonhost: screen hold ended by holding both volume buttons", "addon", id)
		buttonChime()
	}
}
