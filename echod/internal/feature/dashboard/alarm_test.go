//go:build !dot

package dashboard

import (
	"testing"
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
