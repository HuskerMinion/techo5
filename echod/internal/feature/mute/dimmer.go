package mute

import (
	"log/slog"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/feature/light"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/privacy"
)

// dimmer is the brightness of a mute light with a range: the slider, or the light in the room while adaptive
// brightness is on.
type dimmer struct {
	slider *esphome.Number
	light  privacy.Dimmer

	mu   sync.Mutex
	room light.RoomLevel
}

func newDimmer(mutedLight privacy.Dimmer, save func(percent int) error) *dimmer {
	d := &dimmer{
		slider: &esphome.Number{
			Base: esphome.Base{
				ObjectID: "mute_led_brightness",
				DeviceID: component.DeviceMicrophone,
				Name:     "Mute LED brightness",
				Icon:     "mdi:brightness-6",
				Category: esphome.CategoryConfig,
			},
			Min: 1, Max: 100, Step: 1, Unit: "%",
			Mode: esphome.NumberSlider,
		},
		light: mutedLight,
	}
	d.slider.Set(100)
	d.slider.OnCommand = func(percent float32) {
		d.slider.Set(percent)
		d.show()
		if err := save(int(percent)); err != nil {
			slog.Error("saving mute LED brightness failed", "err", err)
		}
	}
	return d
}

func followRoom(d *dimmer) {
	light.OnRoomLevel(func(room light.RoomLevel) {
		d.mu.Lock()
		d.room = room
		d.mu.Unlock()
		d.show()
	})
}

func (d *dimmer) restore(percent int) {
	d.slider.Set(float32(percent))
	d.show()
	slog.Info("restored", "what", d.slider.ObjectID, "percent", percent)
}

func (d *dimmer) show() {
	d.mu.Lock()
	defer d.mu.Unlock()
	level := float64(d.slider.Get()) / 100
	if d.room.On {
		level = d.room.Level
	}
	if err := d.light.SetLevel(level); err != nil {
		slog.Error("setting mute LED brightness failed", "level", level, "err", err)
	}
}
