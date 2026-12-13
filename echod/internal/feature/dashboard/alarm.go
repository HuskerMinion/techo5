//go:build !dot

package dashboard

import (
	"strings"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// What an alarm panel's supported_features says it can do, as Home Assistant numbers them
// (AlarmControlPanelEntityFeature).
const (
	AlarmArmHome         = 1
	AlarmArmAway         = 2
	AlarmArmNight        = 4
	AlarmTrigger         = 8 // never offered by the screen
	AlarmArmCustomBypass = 16
	AlarmArmVacation     = 32
)

// AlarmNow is what an alarm panel is doing, from what Home Assistant last said: for its sheet, which
// arms and disarms it.
type AlarmNow struct {
	Entity, Name, State string
	// Features is its supported_features.
	Features int
	// CodeFormat is "number", "text", or empty for a panel that asks for no code.
	CodeFormat string
	// ArmRequired is whether arming needs the code as disarming does (code_arm_required, true when the
	// panel does not say).
	ArmRequired bool
}

// Can is whether the panel supports a feature.
func (a AlarmNow) Can(feature int) bool { return a.Features&feature != 0 }

// AlarmNow is an alarm panel on the drawn page as Home Assistant last said. It is false for anything
// that is not an alarm panel there.
func (f *Feature) AlarmNow(entity string) (AlarmNow, bool) {
	if !strings.HasPrefix(entity, "alarm_control_panel.") {
		return AlarmNow{}, false
	}
	f.mu.Lock()
	s := f.drawn
	f.mu.Unlock()
	if s == nil {
		return AlarmNow{}, false
	}
	s.mu.Lock()
	e, ok := s.states[entity]
	s.mu.Unlock()
	if !ok {
		return AlarmNow{}, false
	}
	return alarmNow(e), true
}

// AlarmOf is an alarm panel read from a state and attributes that came from elsewhere than the drawn
// page: a tile of the Tessera page, whose sheet is this one.
func AlarmOf(entity, state string, attrs map[string]any) AlarmNow {
	return alarmNow(hass.LiveEntity{ID: entity, State: state, Attrs: attrs})
}

// alarmNow reads an alarm panel's state.
func alarmNow(e hass.LiveEntity) AlarmNow {
	a := AlarmNow{Entity: e.ID, State: e.State, ArmRequired: true}
	a.Name, _ = e.Attrs["friendly_name"].(string)
	switch v := e.Attrs["supported_features"].(type) {
	case float64:
		a.Features = int(v)
	case int:
		a.Features = v
	}
	if c, ok := e.Attrs["code_format"].(string); ok {
		switch strings.ToLower(c) {
		case "number":
			a.CodeFormat = "number"
		case "text", "any":
			a.CodeFormat = "text"
		default:
			if c != "" {
				a.CodeFormat = "text" // a regular expression of its own: a code that is not only digits
			}
		}
	}
	if b, ok := e.Attrs["code_arm_required"].(bool); ok {
		a.ArmRequired = b
	}
	return a
}

// Alarm asks an alarm panel to do a service (alarm_control_panel.alarm_disarm, ...), with the code when
// there is one. The call is logged by its service alone, here and below: the code is never written
// anywhere.
func (f *Feature) Alarm(entity, service, code string) {
	f.mu.Lock()
	s := f.drawn
	f.mu.Unlock()
	if s == nil || !strings.HasPrefix(entity, "alarm_control_panel.") {
		return
	}
	data := map[string]any{"entity_id": entity}
	if code != "" {
		data["code"] = code
	}
	domain, name, _ := strings.Cut(service, ".")
	s.callVia(entity, domain, name, data, nil, nil)
}
