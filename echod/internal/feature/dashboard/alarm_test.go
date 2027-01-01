//go:build !dot

package dashboard

import (
	"testing"
	"time"
)

// An alarm panel is read for its sheet: the features it supports, the kind of code it asks for, and
// whether arming needs it (true unless the panel says not).
func TestAnAlarmPanelIsReadForItsSheet(t *testing.T) {
	a := AlarmOf("alarm_control_panel.house", "disarmed", map[string]any{"friendly_name": "House",
		"supported_features": 35.0, "code_format": "number", "code_arm_required": false})
	if a.Name != "House" || a.State != "disarmed" || !a.Can(AlarmArmHome) || !a.Can(AlarmArmAway) || a.Can(AlarmArmNight) ||
		!a.Can(AlarmArmVacation) || a.CodeFormat != "number" || a.ArmRequired {
		t.Errorf("read %+v", a)
	}
	b := AlarmOf("alarm_control_panel.shed", "armed_home", map[string]any{"code_format": "text"})
	if b.CodeFormat != "text" || !b.ArmRequired || b.Features != 0 {
		t.Errorf("read %+v", b)
	}
	c := AlarmOf("alarm_control_panel.gate", "disarmed", map[string]any{"code_format": nil, "supported_features": 1.0})
	if c.CodeFormat != "" || !c.Can(AlarmArmHome) {
		t.Errorf("read %+v", c)
	}
}

// A Tessera tile's extras are read: the code that sends itself, the code saved on Home Assistant's side
// (so no keypad), and the refusal.
func TestAnAlarmPanelReadsATessTilesExtras(t *testing.T) {
	a := AlarmOf("alarm_control_panel.house", "armed_home", map[string]any{"code_format": "number",
		"techo5_send_after": 5.0, "techo5_failed": []any{3.0, "code", ""}})
	if a.SendAfter != 5 || a.CodeFormat != "number" || !a.Refusal.Some || a.Refusal.ID != 3 || a.Refusal.Kind != "code" {
		t.Errorf("read %+v", a)
	}
	b := AlarmOf("alarm_control_panel.house", "armed_home", map[string]any{"code_format": "number", "techo5_code_saved": true,
		"techo5_failed": []any{4.0, "open", "Back door"}})
	if b.CodeFormat != "" || b.Refusal.Kind != "open" || b.Refusal.Names != "Back door" {
		t.Errorf("read %+v", b)
	}
	if c := AlarmOf("alarm_control_panel.house", "armed_home", map[string]any{"techo5_send_after": 9.0, "techo5_failed": []any{1.0, "other"}}); c.SendAfter != 0 || c.Refusal.Some {
		t.Errorf("read %+v", c)
	}
}

// The entry delay and the quiet option are read.
func TestAnAlarmPanelReadsTheEntryDelay(t *testing.T) {
	a := AlarmOf("alarm_control_panel.house", "pending", map[string]any{"techo5_ae": 1800000000.0, "techo5_ad": 30.0, "techo5_wake_off": true})
	if a.EndsAt.Unix() != 1800000000 || a.Delay != 30*time.Second || !a.WakeOff {
		t.Errorf("read %+v", a)
	}
}
