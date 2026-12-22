//go:build !dot

package dashboard

import (
	"context"
	"image/color"
	"log/slog"
	"strings"
	"unicode"

	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// A dashboard drawn a room at a time (Dashboard as Rooms): each section of a sections view that has a
// heading card is a room, a page of its own with no scrolling. What goes where is read from the kinds
// of card, not their order, so a section is laid out in Home Assistant's editor as the owner likes and
// still looks like a room in a browser:
//
//   - the heading card is the room's name;
//   - its badges that do nothing when touched are the sensor line, and those with an action (a tap, a
//     hold or a double tap that is not none, as Home Assistant's own badge decides it is a button) are
//     round mode buttons;
//   - the tiles directly in the section are the big tile, one at a time;
//   - the first grid (or horizontal stack) is the row of small tiles.
//
// Anything else in the section is left out of the room, so a graph or a markdown card can stay on the
// dashboard for the browser without getting in the way here.

// Room is one room of the page.
type Room struct {
	Name string
	// Here is the room whose name is the device's own area in Home Assistant: the one the page starts
	// on, so each screen opens on its own room.
	Here bool
	// Sensors and Modes are the heading's badges: Value is the words the badge shows (its state, as a
	// rule), Icon its icon, empty where the badge shows none. A mode's Tap is its badge's tap, nil for
	// one that only holds or double-taps; a sensor's is always nil.
	Sensors []Tile
	Modes   []Tile
	// Big are the section's own tiles, shown one at a time; Small the tiles of its grid.
	Big   []Tile
	Small []Tile
	// Background is the section's own background, when it has one.
	Background RoomBackground
}

// roomNode is a section compiled as a room.
type roomNode struct {
	name    textRef
	vis     []cond // the section's visibility
	sensors []badge
	modes   []badge
	big     []node
	small   node
	bg      RoomBackground
}

// RoomBackground is a section's background as Home Assistant draws it: a color laid over the page at
// an opacity. Set false is none. A section that asks for a background without a color has Color unset
// (alpha 0) and is drawn in the page's card color, as Home Assistant draws one in its theme's; Accent
// is one in the theme's primary or accent color.
type RoomBackground struct {
	Set     bool
	Color   color.RGBA
	Accent  bool
	Opacity float64 // 0 to 1
}

// sectionBackground reads a section's background: true, or {color, opacity}, the opacity in percent and
// 50 when not given (the frontend's DEFAULT_SECTION_BACKGROUND_OPACITY).
func sectionBackground(v any) RoomBackground {
	b := RoomBackground{Set: true, Opacity: 0.5}
	switch x := v.(type) {
	case bool:
		if !x {
			return RoomBackground{}
		}
	case raw:
		if n, ok := x["opacity"].(float64); ok {
			b.Opacity = min(max(n/100, 0), 1)
		}
		switch name, _ := x["color"].(string); strings.ToLower(strings.TrimSpace(name)) {
		case "":
		case "primary", "accent":
			b.Accent = true
		default:
			c, ok := CardColor(x["color"])
			if !ok {
				return RoomBackground{} // a color it cannot read: the page as it would be without one
			}
			b.Color = c
		}
	default:
		return RoomBackground{}
	}
	return b
}

// badge is one of a heading card's badges.
type badge struct {
	item   tileItem
	conds  []cond
	noIcon bool // show_icon: false
	// words is what the badge shows beside its icon: "state" (the default), "name", both, or neither.
	state, name bool
}

// roomOf makes a section a room, nil for a section without a heading card, which is no room. compiled
// is its cards as the cards layout compiled them, one for each (cardsEach), and vis its visibility: the
// room is made of them rather than compiling the section a second time.
func (c *compiler) roomOf(section raw, compiled []node, vis []cond) *roomNode {
	cards, _ := section["cards"].([]any)
	var r *roomNode
	var big []node
	var small node
	for i, item := range cards {
		card, ok := item.(raw)
		if !ok || i >= len(compiled) {
			continue
		}
		kind := str(card, "type")
		switch {
		case kind == "heading" && r == nil:
			r = &roomNode{name: headingText(compiled[i])}
			// Home Assistant took badges as entities before 2024.11, and still reads them, after the
			// badges, as it moves them over.
			for _, key := range []string{"badges", "entities"} {
				list, _ := card[key].([]any)
				for _, v := range list {
					b, ok := c.badgeOf(v)
					if !ok {
						continue
					}
					if hasActions(v) {
						r.modes = append(r.modes, b)
					} else {
						b.item.action = &Action{}
						r.sensors = append(r.sensors, b)
					}
				}
			}
		case entityCards[kind]:
			if n := compiled[i]; n != nil {
				big = append(big, n)
			}
		case (kind == "grid" || kind == "horizontal-stack") && small == nil:
			small = compiled[i]
		}
	}
	if r == nil {
		return nil
	}
	r.big, r.small = big, small
	r.vis = vis
	r.bg = sectionBackground(section["background"])
	return r
}

// headingText is the words of a compiled heading card, the room's name: the heading's own, under the
// card's visibility if it has any (a room is named whether or not its heading shows).
func headingText(n node) textRef {
	if cn, ok := n.(condNode); ok {
		n = cn.child
	}
	if h, ok := n.(headingNode); ok {
		return h.text
	}
	return textRef{}
}

// badgeOf compiles one heading badge: an entity's (a bare entity id, or type entity) or a button's.
func (c *compiler) badgeOf(v any) (badge, bool) {
	if e, ok := v.(string); ok {
		c.follow(e)
		return badge{item: tileItem{entity: e, action: &Action{}}, state: true}, true
	}
	m, ok := v.(raw)
	if !ok {
		return badge{}, false
	}
	b := badge{conds: c.conditions(m["visibility"], str(m, "entity"))}
	if show, ok := m["show_icon"].(bool); ok && !show {
		b.noIcon = true
	}
	switch str(m, "type") {
	case "", "entity":
		e := str(m, "entity")
		if e == "" {
			return badge{}, false
		}
		c.follow(e)
		b.item = tileItem{entity: e, name: badgeName(m["name"]), icon: str(m, "icon"), color: cardColorOf(m)}
		b.state, b.name = badgeWords(m)
	case "button":
		b.item = tileItem{name: str(m, "text"), icon: str(m, "icon"), fixed: true}
		b.name = b.item.name != ""
		b.noIcon = b.noIcon || b.item.icon == "" // Home Assistant draws a button's icon only when it has one
	default:
		return badge{}, false
	}
	// A badge does nothing unless it says so: Home Assistant's default is none for all three.
	b.item.action = actionOf(m, b.item.entity)
	if b.item.action == nil {
		b.item.action = &Action{} // none, or what the device cannot do (more-info)
	}
	return b, true
}

// badgeName is a badge's name when it gives one as words; the newer forms (a list of the entity's,
// device's and area's names) leave the entity's own.
func badgeName(v any) string {
	s, _ := v.(string)
	return s
}

// badgeWords is which words an entity badge shows: its content (state, name, or both), or before
// content was added, show_state and state_content. The state alone when it says nothing.
func badgeWords(m raw) (state, name bool) {
	if show, ok := m["show_state"].(bool); ok && !show {
		return false, false
	}
	content, ok := m["content"]
	if !ok {
		content, ok = m["state_content"]
	}
	if !ok {
		return true, false
	}
	for _, w := range listOf(content) {
		switch w {
		case "state":
			state = true
		case "name":
			name = true
		}
	}
	return state, name
}

// hasActions is whether a badge does anything when touched, as Home Assistant decides it (hasAction):
// a tap, a hold or a double tap whose action is other than none.
func hasActions(v any) bool {
	m, ok := v.(raw)
	if !ok {
		return false
	}
	for _, key := range []string{"tap_action", "hold_action", "double_tap_action"} {
		if a, ok := m[key].(raw); ok && str(a, "action") != "" && str(a, "action") != "none" {
			return true
		}
	}
	return false
}

// tile is the badge as it is now, false while its conditions hide it.
func (b badge) tile(l look) (Tile, bool) {
	if !all(b.conds, l) {
		return Tile{}, false
	}
	t := b.item.tile(l, "")
	var words []string
	if b.name && t.Name != "" {
		words = append(words, t.Name)
	}
	if b.state && t.Value != "" {
		words = append(words, t.Value)
	}
	t.Value = strings.Join(words, " · ")
	if b.noIcon {
		t.Icon = ""
	}
	return t, true
}

// room is the room as it is now, false while its section's conditions hide it.
func (r roomNode) room(l look, here string) (Room, bool) {
	if !all(r.vis, l) {
		return Room{}, false
	}
	out := Room{Name: r.name.get(l.rendered), Background: r.bg}
	out.Here = here != "" && sameName(out.Name, here)
	for _, b := range r.sensors {
		if t, ok := b.tile(l); ok {
			out.Sensors = append(out.Sensors, t)
		}
	}
	for _, b := range r.modes {
		if t, ok := b.tile(l); ok {
			out.Modes = append(out.Modes, t)
		}
	}
	// The section's tiles are under its name, as the cards layout has them under its heading: an
	// entity's own name is shown without the room's in front of it.
	under := l
	under.room = out.Name
	for _, n := range r.big {
		out.Big = append(out.Big, tilesOf(n, under)...)
	}
	if r.small != nil {
		out.Small = tilesOf(r.small, under)
	}
	return out, true
}

// tilesOf is the tiles a compiled card draws now, leaving out whatever else it draws.
func tilesOf(n node, l look) []Tile {
	var out []Tile
	for _, b := range n.blocks(l) {
		out = append(out, b.Tiles...)
	}
	return out
}

// rooms is the view as rooms, the ones its conditions show.
func (l *lovelaceSource) rooms(lk look) []Room {
	l.mu.Lock()
	rooms, here := l.roomNodes, l.here
	l.mu.Unlock()
	var out []Room
	for _, r := range rooms {
		if room, ok := r.room(lk, here); ok {
			out = append(out, room)
		}
	}
	return out
}

// ownMAC is the address the hardware recorded for this device, empty when it cannot be read; a test's
// own.
var ownMAC = func() string {
	mac, err := layout.FactoryMAC()
	if err != nil {
		return ""
	}
	return mac
}

// hereArea is the name of the area Home Assistant has this device in, empty when it has none or cannot
// say: the device found by the address its hardware recorded, as the home feature finds its speaker.
func hereArea(ctx context.Context, live *hass.Live) string {
	mac := ownMAC()
	if mac == "" {
		return ""
	}
	areas, _, devices, _, err := live.Registries(ctx)
	if err != nil {
		slog.Debug("dashboard: asking Home Assistant which area this device is in", "err", err)
		return ""
	}
	return areaOf(areas, devices, mac)
}

// areaOf is the name of the area of the device with this address. A device Home Assistant added twice
// leaves an entry behind with the address still on it; the one with an area is the one that counts.
func areaOf(areas []hass.Area, devices []hass.Device, mac string) string {
	for _, d := range devices {
		if d.Area == "" {
			continue
		}
		for _, c := range d.Connections {
			if len(c) == 2 && c[0] == "mac" && strings.EqualFold(c[1], mac) {
				for _, a := range areas {
					if a.ID == d.Area {
						return a.Name
					}
				}
			}
		}
	}
	return ""
}

// sameName is whether a room's heading names an area, ignoring case, spaces and punctuation: "Living
// room" is the Living Room area.
func sameName(a, b string) bool {
	norm := func(s string) string {
		var out strings.Builder
		for _, r := range strings.ToLower(s) {
			if unicode.IsLetter(r) || unicode.IsDigit(r) {
				out.WriteRune(r)
			}
		}
		return out.String()
	}
	return norm(a) != "" && norm(a) == norm(b)
}
