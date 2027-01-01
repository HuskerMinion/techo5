package all

import "github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"

// mute_led_brightness is put up only where the mute light has a brightness to choose
// (privacy.LightHasLevels): the Echo Dot 2nd gen's and the Echo 2nd gen's (#1448).
func noLightLevels() []string {
	if privacy.LightHasLevels() {
		return nil
	}
	return []string{"mute_led_brightness"}
}
