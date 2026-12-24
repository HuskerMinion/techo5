package home

import (
	"context"
	"strings"
	"sync"
	"time"

	"github.com/HuskerMinion/techo5/echod/internal/lib/hass"
)

// ownDeviceEvery is how long this device's entry is kept before it is looked up again: somebody may put it
// in another room.
const ownDeviceEvery = time.Hour

var ownDevice struct {
	sync.Mutex
	dev hass.Device
	at  time.Time
}

// OwnDevice is this device as Home Assistant's registry has it, the zero Device where that cannot be told.
// It may ask Home Assistant, so it is for a goroutine of its own.
func OwnDevice(ctx context.Context) hass.Device {
	ownDevice.Lock()
	defer ownDevice.Unlock()
	if ownDevice.dev.ID != "" && time.Since(ownDevice.at) < ownDeviceEvery {
		return ownDevice.dev
	}
	devices, entities, err := hass.Get().Registries(ctx)
	if err != nil {
		return ownDevice.dev // the one it was, if any
	}
	ownDevice.dev, ownDevice.at = myDevice(devices, entities, ownMAC()), time.Now()
	return ownDevice.dev
}

// myDevice is the device with this address that ESPHome provides entities of: an entry left behind by a
// device added twice has the address and no entities (mine).
func myDevice(devices []hass.Device, entities []hass.RegistryEntity, mac string) hass.Device {
	live := map[string]bool{}
	for _, e := range entities {
		if e.Platform == "esphome" {
			live[e.DeviceID] = true
		}
	}
	for _, d := range devices {
		for _, c := range d.Connections {
			if mac != "" && live[d.ID] && len(c) == 2 && c[0] == "mac" && strings.EqualFold(c[1], mac) {
				return d
			}
		}
	}
	return hass.Device{}
}
