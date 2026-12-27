package config

import "time"

// Dashboard is a Home Assistant dashboard on the screen: drawn by the device itself from the
// dashboard's cards, or streamed as pictures from a dashcast server that runs a browser for it.
type Dashboard struct {
	// Mode is how it is shown, one of the DashboardModes; empty is off.
	Mode DashboardMode `json:"mode,omitempty"`

	// Path is the dashboard, as Home Assistant's own address bar has it ("lovelace/0",
	// "dashboard-kitchen/lights"). Empty is the Rooms dashboard when drawn here, and Home
	// Assistant's default one when streamed.
	Path string `json:"path,omitempty"`

	// Server is the dashcast server's address, host:port, and Key what it asks a device for.
	Server string `json:"server,omitempty"`
	Key    string `json:"key,omitempty"`

	// Idle shows the dashboard in place of the clock while nothing else is on the screen, for a
	// screen that is there to show how the house is.
	Idle bool `json:"idle,omitempty"`

	// Kiosk has a streamed dashboard shown without Home Assistant's top bar, which on a small screen
	// is a real slice of it. Only dashcast can do it; a drawn dashboard has no bar to hide.
	Kiosk bool `json:"kiosk,omitempty"`

	// HideHandle leaves the handle off the dashboard's left edge (#564): the bar that says how to leave
	// it. Kept inverted so that a config from before the setting still shows it. The swipe from the edge
	// works either way, and a tap there is the page's.
	HideHandle bool `json:"hide_handle,omitempty"`

	// Known is the dashboards Home Assistant had when last asked, kept so the list of them is there
	// from the start and not only once Home Assistant has been asked again.
	Known []DashboardChoice `json:"known,omitempty"`

	// ReturnAfter is how long, in seconds, a dashboard opened by hand stays up untouched before the
	// clock comes back: 0 is the ten minutes it always was, and a negative value never.
	ReturnAfter int `json:"return_after,omitempty"`

	// Tiles is how big a drawn dashboard's tiles are on the Show: empty for the usual size, "large",
	// or "fill", which lays a view of a few tiles out over the whole screen.
	Tiles string `json:"tiles,omitempty"`

	// Layout is how a drawn dashboard's tile sets its badge and words on the Show: empty for the name
	// beside the badge, or "below", the badge and state along the top and the name under them.
	Layout string `json:"layout,omitempty"`

	// DrawnLayout is how a drawn dashboard is laid out: empty for its cards, or DrawnRooms, a room at
	// a time: each section of a sections view that starts with a heading is a room, its name, its
	// sensors and its modes from the heading and its badges, a big tile from the section's own tiles
	// and a row of small ones from its grid.
	DrawnLayout string `json:"drawn_layout,omitempty"`

	// HideRoomsMenu leaves the menu's pill off the foot of the Rooms page (#1286); a long press opens the
	// ring menu either way. Kept inverted, as HideHandle is.
	HideRoomsMenu bool `json:"hide_rooms_menu,omitempty"`
}

// DrawnRooms is the DrawnLayout that draws a dashboard a room at a time.
const DrawnRooms = "rooms"

// AsRooms is whether a drawn dashboard is drawn a room at a time.
func (d Dashboard) AsRooms() bool { return d.DrawnLayout == DrawnRooms }

// DashboardChoice is one dashboard view: how a list names it, and its path.
type DashboardChoice struct {
	Label    string `json:"label"`
	Path     string `json:"path"`
	Streamed bool   `json:"streamed,omitempty"` // a built-in page only a browser can show
}

type DashboardMode string

const (
	DashboardOff      DashboardMode = ""
	DashboardDrawn    DashboardMode = "drawn"
	DashboardStreamed DashboardMode = "streamed"
	// DashboardTessera is the layout the Tessera add-on sent the screen (feature/tessera), on the Show.
	DashboardTessera DashboardMode = "tessera"
)

// DashboardModes is every mode, in the order a list shows them. Not every device offers every one
// (dashboard.Modes).
func DashboardModes() []DashboardMode {
	return []DashboardMode{DashboardOff, DashboardDrawn, DashboardStreamed, DashboardTessera}
}

// Label is how Home Assistant and the screen name a mode.
func (m DashboardMode) Label() string {
	switch m {
	case DashboardDrawn:
		return "Drawn on the device"
	case DashboardStreamed:
		return "Streamed"
	case DashboardTessera:
		return "Tessera"
	}
	return "Off"
}

type DashboardWriter struct{ st *Store }

func (w DashboardWriter) Mode(v DashboardMode) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Mode = v })
}

func (w DashboardWriter) Path(v string) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Path = v })
}

// Server sets where the dashcast server is and its key together, since one is no use without the
// other.
func (w DashboardWriter) Server(addr, key string) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Server, c.Dashboard.Key = addr, key })
}

func (w DashboardWriter) Kiosk(v bool) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Kiosk = v })
}

// HideHandle sets whether the dashboard's edge handle is left off.
func (w DashboardWriter) HideHandle(v bool) error {
	return w.st.Update(func(c *Config) { c.Dashboard.HideHandle = v })
}

func (w DashboardWriter) Idle(v bool) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Idle = v })
}

func (w DashboardWriter) Known(v []DashboardChoice) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Known = v })
}

func (w DashboardWriter) ReturnAfter(seconds int) error {
	return w.st.Update(func(c *Config) { c.Dashboard.ReturnAfter = seconds })
}

func (w DashboardWriter) Tiles(v string) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Tiles = v })
}

func (w DashboardWriter) Layout(v string) error {
	return w.st.Update(func(c *Config) { c.Dashboard.Layout = v })
}

// DrawnLayout sets how a drawn dashboard is laid out: "" for its cards, or DrawnRooms.
func (w DashboardWriter) DrawnLayout(v string) error {
	return w.st.Update(func(c *Config) { c.Dashboard.DrawnLayout = v })
}

// HideRoomsMenu leaves the menu button off the Rooms page, or shows it.
func (w DashboardWriter) HideRoomsMenu(v bool) error {
	return w.st.Update(func(c *Config) { c.Dashboard.HideRoomsMenu = v })
}

// Return is how long a dashboard opened by hand stays up untouched; ok is false when it
// stays until it is put away.
func (d Dashboard) Return() (after time.Duration, ok bool) {
	switch {
	case d.ReturnAfter < 0:
		return 0, false
	case d.ReturnAfter == 0:
		return 10 * time.Minute, true
	}
	return time.Duration(d.ReturnAfter) * time.Second, true
}
