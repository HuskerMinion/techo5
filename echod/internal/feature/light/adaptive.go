package light

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/component"
	"github.com/HuskerMinion/techo5/echod/internal/config"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/led"
	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/lib/hook"
)

// The brightness is a straight line from the room's lux, averaged over about three seconds, as in Fire OS
// (ledcontroller of NS65751: response time 3 s, 0 to 100 lx until its sensor library gives other limits).
const (
	adaptiveFullLux   = 100.0
	adaptiveSmoothing = 3 * time.Second

	// adaptiveSteps is how many levels there are: a finer one changes no LED.
	adaptiveSteps = 255.0

	// adaptiveLowest is for the ring. Fire OS goes down to 0.005, where a color has one step per channel left.
	adaptiveLowest = 10.0 / 255

	adaptiveReadEvery = time.Second

	// adaptiveStep is shorter than adaptiveReadEvery so the ring fades from one reading to the next.
	adaptiveStep = 100 * time.Millisecond
)

// RoomLevel is what adaptive brightness makes of the light in the room.
type RoomLevel struct {
	On bool

	// Level is from 0 in the dark to 1.
	Level float64
}

// OnRoomLevel calls listener after each change of the level, for a light that is not on the ring or has a
// look of its own for adaptive brightness.
func OnRoomLevel(listener func(RoomLevel)) { roomLevel.Listen(listener) }

var roomLevel hook.Hook[RoomLevel]

// Adaptive is the switch that sets the brightness of the ring from the light in the room.
type Adaptive struct {
	toggle *esphome.Switch
	light  *Light
	driver *led.Driver

	// read is the light sensor, nil on a device without one.
	read func() (float64, bool)

	// changed wakes Run after the switch was used.
	changed chan struct{}

	mu       sync.Mutex
	target   float64 // the last reading in lux, at most adaptiveFullLux
	smoothed float64
	applied  RoomLevel
}

func init() {
	var read func() (float64, bool)
	if led.HasRing {
		read = metrics.Reader{}.FindLux()
	}
	// Before the light, so that it is restored at the right brightness.
	component.Register(component.Device, buildAdaptive(Get(), led.Get(), read), component.Order(9))
}

func buildAdaptive(light *Light, driver *led.Driver, read func() (float64, bool)) *Adaptive {
	adaptive := &Adaptive{
		toggle: &esphome.Switch{Base: esphome.Base{
			ObjectID: "ring_adaptive_brightness",
			Name:     "Adaptive brightness",
			Icon:     "mdi:brightness-auto",
			Category: esphome.CategoryConfig,
			DeviceID: component.DeviceRing,
		}},
		light:   light,
		driver:  driver,
		read:    read,
		changed: make(chan struct{}, 1),
	}
	adaptive.toggle.OnCommand = func(on bool) {
		if err := config.Set().Ring().Adaptive(on); err != nil {
			slog.Error("saving adaptive ring brightness failed", "err", err)
		}
		adaptive.set(on)
		light.refresh()
	}
	return adaptive
}

func (a *Adaptive) Name() string { return "adaptive ring brightness" }

func (a *Adaptive) Entities() []esphome.Entity {
	if a.read == nil {
		return nil
	}
	return []esphome.Entity{a.toggle}
}

func (a *Adaptive) Restore(saved config.Config) {
	if a.read == nil {
		return
	}
	a.set(saved.Ring.Adaptive)
	slog.Info("restored", "what", a.toggle.ObjectID, "on", saved.Ring.Adaptive)
}

// set starts from the light in the room at this moment, without a fade.
func (a *Adaptive) set(on bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.toggle.Set(on)
	if on {
		a.target = adaptiveFullLux
		a.sample()
		a.smoothed = a.target
	}
	a.apply()
	select {
	case a.changed <- struct{}{}:
	default:
	}
}

// sample takes a reading. Without one, the last stays in use. The caller holds mu.
func (a *Adaptive) sample() {
	if lux, ok := a.read(); ok {
		// Limited before the smoothing: from a very bright room, the ring otherwise dims seconds too late.
		a.target = min(lux, adaptiveFullLux)
	}
}

func (a *Adaptive) fade(elapsed time.Duration) {
	a.smoothed += (1 - math.Exp(-elapsed.Seconds()/adaptiveSmoothing.Seconds())) * (a.target - a.smoothed)
}

func (a *Adaptive) level() RoomLevel {
	if !a.toggle.Get() {
		return RoomLevel{}
	}
	return RoomLevel{On: true, Level: math.Round(a.smoothed/adaptiveFullLux*adaptiveSteps) / adaptiveSteps}
}

// apply hands a changed level to the ring and the listeners. The caller holds mu.
func (a *Adaptive) apply() {
	room := a.level()
	if room == a.applied {
		return
	}
	a.applied = room
	if err := a.driver.SetAdaptive(room.On, max(room.Level, adaptiveLowest)); err != nil {
		slog.Error("adaptive ring brightness failed", "err", err)
	}
	roomLevel.Emit(room)
}

func (a *Adaptive) Run(ctx context.Context) error {
	for ctx.Err() == nil {
		if a.toggle.Get() {
			a.follow(ctx)
			continue
		}
		select {
		case <-ctx.Done():
		case <-a.changed:
		}
	}
	return nil
}

// follow keeps the level at the light in the room until the switch is off.
func (a *Adaptive) follow(ctx context.Context) {
	ticker := time.NewTicker(adaptiveStep)
	defer ticker.Stop()
	for step := 1; a.toggle.Get(); step++ {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		a.mu.Lock()
		if step%int(adaptiveReadEvery/adaptiveStep) == 0 {
			a.sample()
		}
		a.fade(adaptiveStep)
		a.apply()
		a.mu.Unlock()
	}
}
