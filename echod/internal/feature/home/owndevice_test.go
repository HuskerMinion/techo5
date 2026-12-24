package home

import (
	"testing"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// Of two entries with this device's address the one with entities is it.
func TestMyDeviceIsTheOneWithEntities(t *testing.T) {
	at := [][]string{{"mac", "aa:bb:cc:dd:ee:02"}}
	devices := []hass.Device{{ID: "old", Connections: at}, {ID: "now", Area: "hall", Connections: at}, {ID: "other", Connections: [][]string{{"mac", "aa:bb:cc:dd:ee:03"}}}}
	entities := []hass.RegistryEntity{{ID: "switch.a", DeviceID: "now", Platform: "esphome"}, {ID: "media_player.b", DeviceID: "old", Platform: "music_assistant"}, {ID: "switch.c", DeviceID: "other", Platform: "esphome"}}
	if d := myDevice(devices, entities, "AA:BB:CC:DD:EE:02"); d.ID != "now" || d.Area != "hall" {
		t.Errorf("this device is %+v", d)
	}
	if d := myDevice(devices, entities, ""); d.ID != "" {
		t.Errorf("without an address this device is %+v", d)
	}
}
