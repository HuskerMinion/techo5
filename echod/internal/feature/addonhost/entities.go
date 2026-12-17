package addonhost

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/addons"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/layout"
	"github.com/HuskerMinion/techo5/echod/pkg/addonapi"
)

// What an add-on adds to Home Assistant: a button for each command that needs no arguments, and the
// entities its addon.json declares, at most addonapi.MaxEntities, every object id under its own
// prefix (addons.ObjectPrefix: addon_<id>_<name>), so none can take the name of one of the device's
// own. Home Assistant reads the entity list once per connection; an install, an update or a removal
// asks for a reconnect (feature/addons), which is how they come and go. Their states are not saved:
// an add-on sets them again after hello.

// addonEntities is one add-on's entities.
type addonEntities struct {
	spec entitySpec // what they were made from; kept across version bumps that change none of it
	list []esphome.Entity
	byID map[string]esphome.Entity // the declared ones, by their id in addon.json
}

// entitySpec is everything build reads from an add-on's grant and name. When an update leaves this
// unchanged, the live *esphome.Entity pointers Home Assistant already subscribed to stay in place so
// entity.set and commands keep working without a reconnect.
type entitySpec struct {
	name     string
	place    string
	hasCmds  bool
	hasEnts  bool
	commands []string
	entities []addonapi.Entity
}

func specOf(g addons.APIGrant, name string) entitySpec {
	caps := g.Capabilities()
	sp := entitySpec{
		name:    name,
		place:   g.Place,
		hasCmds: has(caps, addonapi.CapCommands),
		hasEnts: has(caps, addonapi.CapEntities),
	}
	if sp.hasCmds {
		for _, c := range g.Man.Commands {
			if c.NeedsNothing() {
				sp.commands = append(sp.commands, c.Name)
			}
		}
	}
	if sp.hasEnts {
		sp.entities = make([]addonapi.Entity, len(g.Man.Entities))
		for i, e := range g.Man.Entities {
			e.Options = slices.Clone(e.Options)
			sp.entities[i] = e
		}
	}
	return sp
}

func (a entitySpec) equal(b entitySpec) bool {
	if a.name != b.name || a.place != b.place || a.hasCmds != b.hasCmds || a.hasEnts != b.hasEnts || !slices.Equal(a.commands, b.commands) {
		return false
	}
	return slices.EqualFunc(a.entities, b.entities, sameEntity)
}

func sameEntity(a, b addonapi.Entity) bool {
	return a.Domain == b.Domain && a.ID == b.ID && a.Name == b.Name && a.Icon == b.Icon &&
		a.Unit == b.Unit && a.Text == b.Text && a.Category == b.Category && a.Min == b.Min && a.Max == b.Max && a.Step == b.Step &&
		slices.Equal(a.Options, b.Options)
}

// entitiesOf is an add-on's entities, as Home Assistant was last given them.
func (h *Host) entitiesOf(id string) *addonEntities {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.entities[id]
}

// set gives one of them a state, already checked against its declaration (addonapi.Entity.CheckState).
func (a *addonEntities) set(id string, state any) error {
	switch e := a.byID[id].(type) {
	case *esphome.Sensor:
		e.Set(float32(state.(float64)))
	case *esphome.TextSensor:
		e.Set(state.(string))
	case *esphome.BinarySensor:
		e.Set(state.(bool))
	case *esphome.Switch:
		e.Set(state.(bool))
	case *esphome.Select:
		e.Set(state.(string))
	case *esphome.Number:
		e.Set(float32(state.(float64)))
	case *esphome.Text:
		e.Set(state.(string))
	default:
		return addonapi.Errorf(addonapi.CodeBadRequest, "the add-on has no entity %q with a state", id)
	}
	return nil
}

// ensureEntities makes g's entities before its socket opens, so an entity.set sent right after hello
// lands on the entities Home Assistant is about to list rather than failing before Entities runs.
func (h *Host) ensureEntities(g addons.APIGrant) {
	if !addons.Supported() {
		return
	}
	name := g.Name
	if name == "" {
		name = h.names()[g.ID]
	}
	if name == "" {
		name = g.ID
	}
	spec := specOf(g, name)
	h.mu.Lock()
	defer h.mu.Unlock()
	if ae := h.entities[g.ID]; ae == nil || !ae.spec.equal(spec) {
		h.entities[g.ID] = h.build(g, name, spec)
	}
}

// Entities is every installed add-on's that speaks the API and was granted them.
func (h *Host) Entities() []esphome.Entity {
	if !addons.Supported() {
		return nil
	}
	names := h.names()
	grants := h.grants()
	h.follow(grants)
	h.mu.Lock()
	defer h.mu.Unlock()
	keep := map[string]bool{}
	var out []esphome.Entity
	for _, g := range grants {
		keep[g.ID] = true
		name := g.Name
		if name == "" {
			name = names[g.ID]
		}
		if name == "" {
			name = g.ID
		}
		spec := specOf(g, name)
		ae := h.entities[g.ID]
		if ae == nil || !ae.spec.equal(spec) {
			ae = h.build(g, name, spec)
			h.entities[g.ID] = ae
		}
		out = append(out, ae.list...)
	}
	for id := range h.entities {
		if !keep[id] {
			delete(h.entities, id)
		}
	}
	out = append(out, h.micEntities()...)
	return out
}

// words is a name as an entity's: "start_cooking" as "start cooking".
func words(s string) string { return strings.ReplaceAll(s, "_", " ") }

// categoryOf is the manifest's entity category as the device's API names it; the manifest check let
// nothing else through, and none is the default.
func categoryOf(c string) esphome.EntityCategory {
	switch c {
	case addonapi.CategoryConfig:
		return esphome.CategoryConfig
	case addonapi.CategoryDiagnostic:
		return esphome.CategoryDiagnostic
	}
	return esphome.CategoryNone
}

// deviceOf is the sub-device for the page the catalog gave an add-on (APIGrant.Place): 0, the device's
// own page, for none and for a page this device does not list (api.subDevices), where Home Assistant
// would have no page to put the entity on.
func deviceOf(place string) uint32 {
	switch {
	case place == addonapi.PagePlayback:
		return component.DevicePlayback
	case place == addonapi.PageMicrophone && layout.HasMicrophone():
		return component.DeviceMicrophone
	case place == addonapi.PageRing && led.HasRing:
		return component.DeviceRing
	}
	return 0
}

// build makes an add-on's entities from its grant.
func (h *Host) build(g addons.APIGrant, name string, spec entitySpec) *addonEntities {
	id, prefix := g.ID, addons.ObjectPrefix(g.ID)
	ae := &addonEntities{spec: spec, byID: map[string]esphome.Entity{}}
	dev := deviceOf(spec.place)
	if spec.hasCmds {
		for _, cmd := range spec.commands {
			ae.list = append(ae.list, &esphome.Button{
				Base: esphome.Base{ObjectID: prefix + cmd, Name: name + " " + words(cmd), Icon: "mdi:puzzle", DeviceID: dev},
				// It runs on Home Assistant's connection: the command is sent and not waited for.
				OnPress: func() {
					if _, err := h.srv.Command(context.Background(), id, cmd, nil, "button", false); err != nil {
						logCommand(id, cmd, err)
					}
				},
			})
		}
	}
	if !spec.hasEnts {
		return ae
	}
	for _, e := range g.Man.Entities {
		objectID, label, icon := prefix+e.ID, name+" "+e.Name, e.Icon
		cat := categoryOf(e.Category)
		base := func() esphome.Base {
			return esphome.Base{ObjectID: objectID, Name: label, Icon: icon, Category: cat, DeviceID: dev}
		}
		eid := e.ID
		// A command from Home Assistant is the add-on's to carry out: it is told, and sets the state
		// itself once it has, so the entity never says what did not happen.
		tell := func(state any) {
			h.srv.EntityCommand(id, addonapi.EntityCommand{ID: eid, State: state})
		}
		var ent esphome.Entity
		switch e.Domain {
		case addonapi.DomainSensor:
			if e.Text {
				ent = &esphome.TextSensor{Base: base()}
			} else {
				ent = &esphome.Sensor{Base: base(), Unit: e.Unit}
			}
		case addonapi.DomainBinarySensor:
			ent = &esphome.BinarySensor{Base: base()}
		case addonapi.DomainSwitch:
			ent = &esphome.Switch{Base: base(), OnCommand: func(v bool) { tell(v) }}
		case addonapi.DomainSelect:
			ent = &esphome.Select{Base: base(), Options: e.Options, OnCommand: func(v string) { tell(v) }}
		case addonapi.DomainNumber:
			ent = &esphome.Number{Base: base(), Min: e.Min, Max: e.Max, Step: e.Step, Unit: e.Unit,
				OnCommand: func(v float32) { tell(float64(v)) }}
		case addonapi.DomainText:
			limit := uint32(e.Max)
			if limit == 0 {
				limit = addonapi.MaxEntityText
			}
			// The add-on is told only text its entity could hold (no control characters), and sets the
			// state once it has taken it.
			ent = &esphome.Text{Base: base(), MaxLength: limit, Mode: esphome.TextPlain, OnCommand: func(v string) {
				if err := e.CheckState(v); err != nil {
					// The error names the entity and its limit, never the text.
					slog.Debug("addonhost: text from Home Assistant not passed on", "addon", id, "err", err)
					return
				}
				tell(v)
			}}
		case addonapi.DomainButton:
			ent = &esphome.Button{Base: base(), OnPress: func() {
				h.srv.EntityCommand(id, addonapi.EntityCommand{ID: eid, Press: true})
			}}
		default:
			continue
		}
		ae.list = append(ae.list, ent)
		ae.byID[e.ID] = ent
	}
	return ae
}

// Actions is addon_command: Home Assistant calling an add-on's command with its arguments as JSON, and
// answered with what the add-on says back, which Home Assistant can speak on the device that heard the
// sentence. Home Assistant passes every argument on every call, so args is "" or "{}" for none.
func (h *Host) Actions() []*esphome.Action {
	if !addons.Supported() {
		return nil
	}
	return []*esphome.Action{{
		Name: "addon_command",
		Args: []esphome.Arg{
			{Name: "addon", Type: esphome.ArgString},
			{Name: "command", Type: esphome.ArgString},
			{Name: "args", Type: esphome.ArgString},
		},
		Answers: true,
		Run: func(c esphome.Call) (any, error) {
			id, cmd := strings.TrimSpace(c.String("addon")), strings.TrimSpace(c.String("command"))
			text, err := h.Command(id, cmd, strings.TrimSpace(c.String("args")))
			if err != nil {
				logCommand(id, cmd, err)
				return nil, fmt.Errorf("addon_command: %v", err)
			}
			return map[string]string{"text": text}, nil
		},
	}}
}
