package hass

import (
	"context"
	"encoding/json"
)

// Area is a room as Home Assistant's area registry has it.
type Area struct {
	ID       string `json:"area_id"`
	Name     string `json:"name"`
	Floor    string `json:"floor_id"`
	Icon     string `json:"icon"`
	Temp     string `json:"temperature_entity_id"`
	Humidity string `json:"humidity_entity_id"`
}

// Floor is a level of the house, which areas sit on.
type Floor struct {
	ID    string `json:"floor_id"`
	Name  string `json:"name"`
	Level *int   `json:"level"`
}

// Device is a device's area, which its entities are in unless they say otherwise, and the addresses the
// device is known by. A connection is a [type, value] pair, and the address the hardware recorded is the
// one that survives a rename, a reinstall and a new address.
type Device struct {
	ID          string     `json:"id"`
	Area        string     `json:"area_id"`
	Connections [][]string `json:"connections"`
}

// Registered is an entity as the registry lists it for display: where it is, whether it is one to
// show at all (settings and diagnostics are not, and nor is anything hidden), and how many decimals
// its number is shown with. The precision lives in the registry, not in the state's attributes: it is
// the owner's own setting, or else the one the integration suggests, and nil when there is neither.
// Platform and TranslationKey are the integration behind it and its key in that integration's icons
// and words, which Home Assistant's frontend picks an entity's icon and state words by (#760); Icon is
// one set in the entity's settings, which its state's icon attribute also carries.
type Registered struct {
	ID             string `json:"ei"`
	Device         string `json:"di"`
	Area           string `json:"ai"`
	Category       *int   `json:"ec"`
	Hidden         bool   `json:"hb"`
	Precision      *int   `json:"dp"`
	Platform       string `json:"pl"`
	TranslationKey string `json:"tk"`
	Icon           string `json:"ic"`
}

// Precisions is the display precision of each entity that has one, by entity id.
func Precisions(entities []Registered) map[string]int {
	out := map[string]int{}
	for _, e := range entities {
		if e.Precision != nil && *e.Precision >= 0 {
			out[e.ID] = *e.Precision
		}
	}
	return out
}

// DisplayPrecision is the display precision of each entity that has one, by entity id, from the
// listing Home Assistant's own frontend formats numbers with. Registries reads the same listing; this
// is for a dashboard that wants nothing else from the registries.
func (l *Live) DisplayPrecision(ctx context.Context) (map[string]int, error) {
	list, err := l.DisplayListing(ctx)
	if err != nil {
		return nil, err
	}
	return Precisions(list), nil
}

// DisplayListing is every entity as the registry lists it for display (Registered).
func (l *Live) DisplayListing(ctx context.Context) ([]Registered, error) {
	raw, err := l.Call(ctx, map[string]any{"type": "config/entity_registry/list_for_display"})
	if err != nil {
		return nil, err
	}
	var display struct {
		Entities []Registered `json:"entities"`
	}
	if err := json.Unmarshal(raw, &display); err != nil {
		return nil, err
	}
	return display.Entities, nil
}

// Registries is the house's areas, floors, devices and entities.
func (l *Live) Registries(ctx context.Context) (areas []Area, floors []Floor, devices []Device, entities []Registered, err error) {
	if err = l.list(ctx, "config/area_registry/list", &areas); err != nil {
		return
	}
	// Older Home Assistant has no floors; the areas stand without them.
	_ = l.list(ctx, "config/floor_registry/list", &floors)
	if err = l.list(ctx, "config/device_registry/list", &devices); err != nil {
		return
	}
	var display struct {
		Entities []Registered `json:"entities"`
	}
	if err = l.list(ctx, "config/entity_registry/list_for_display", &display); err != nil {
		return
	}
	entities = display.Entities
	return
}

// AreasAndDevices is the area and device registries alone: for a caller that wants to know which area
// a device is in, without the floors or the entity listing Registries reads too, which in a large house
// is by far the biggest of them.
func (l *Live) AreasAndDevices(ctx context.Context) (areas []Area, devices []Device, err error) {
	if err = l.list(ctx, "config/area_registry/list", &areas); err != nil {
		return nil, nil, err
	}
	if err = l.list(ctx, "config/device_registry/list", &devices); err != nil {
		return nil, nil, err
	}
	return areas, devices, nil
}

// list reads one of Home Assistant's registries, by its list command, into into.
func (l *Live) list(ctx context.Context, kind string, into any) error {
	raw, err := l.Call(ctx, map[string]any{"type": kind})
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// RegistryEntity is an entity as the full entity registry lists it, with the device it belongs to and the
// integration that provides it. Registered is the display listing instead, which is built for drawing:
// its entity id and platform go by short names, and an older Home Assistant may leave the platform out.
type RegistryEntity struct {
	ID       string `json:"entity_id"`
	DeviceID string `json:"device_id"`
	Platform string `json:"platform"`
}

// Registries is the device and entity registries as a caller needs them to work out which entity belongs
// to which device: every device with the addresses it is known by, and every entity with the device and
// the integration behind it. Live.Registries reads the same two registries for a dashboard, which wants
// areas and the display listing instead. Both commands are websocket-only, and one connection answers
// both.
func (c *Client) Registries(ctx context.Context) (devices []Device, entities []RegistryEntity, err error) {
	s, err := c.wsOpen(ctx)
	if err != nil {
		return nil, nil, err
	}
	defer s.conn.Close()

	get := func(kind string, into any) error {
		raw, err := s.call(map[string]any{"type": kind})
		if err != nil {
			return err
		}
		return json.Unmarshal(raw, into)
	}
	if err = get("config/device_registry/list", &devices); err != nil {
		return nil, nil, err
	}
	if err = get("config/entity_registry/list", &entities); err != nil {
		return nil, nil, err
	}
	return devices, entities, nil
}
