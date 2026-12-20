//go:build dot && cannoli && !brownie && !churro && !laser

package diag

import (
	"context"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// boardTempZone is the Echo Dot 5th gen's board thermistor nearest the room (#885). It tracks
// ambient temperature at a per-unit offset above the room and runs slightly high for about 100
// minutes after playback; ap_ntc2 reads flat on this board and is ignored.
const boardTempZone = "ap_ntc0"

// boardTempEvery is how often the board temperature is sampled and published. A variable so unit
// tests can shorten it.
var boardTempEvery = time.Minute

// boardTemp exposes the raw ap_ntc0 reading as a diagnostic sensor, disabled by default in Home
// Assistant so users who want an approximate room reading can enable it and apply their own offset
// in a Home Assistant template sensor.
type boardTemp struct {
	reader metrics.Reader
	sensor *esphome.Sensor

	mu sync.Mutex
	at time.Time
}

func newBoardTemp(r metrics.Reader) *boardTemp {
	return &boardTemp{
		reader: r,
		sensor: &esphome.Sensor{
			Base: esphome.Base{
				ObjectID:          "board_temperature",
				Name:              "Board temperature (near room)",
				Icon:              "mdi:thermometer",
				Category:          esphome.CategoryDiagnostic,
				DisabledByDefault: true,
			},
			Unit:        "°C",
			DeviceClass: "temperature",
			StateClass:  esphome.StateClassMeasurement,
			Decimals:    1,
		},
	}
}

func (b *boardTemp) entities() []esphome.Entity {
	if b == nil || b.sensor == nil {
		return nil
	}
	return []esphome.Entity{b.sensor}
}

// start samples the thermistor in the background at start-up and about once a minute after.
func (b *boardTemp) start(ctx context.Context) {
	if b == nil || b.sensor == nil {
		return
	}
	safe.Go("board temperature", func() { b.run(ctx) })
}

// run reads the thermistor immediately so Home Assistant gets a value at start-up, then waits
// boardTempEvery between samples so it never updates faster than once a minute regardless of the
// Metrics interval setting.
func (b *boardTemp) run(ctx context.Context) {
	for {
		b.sample(time.Now())
		t := time.NewTimer(boardTempEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// sample reads ap_ntc0 and publishes it, at most once per boardTempEvery. A missing or unreadable
// zone is left alone so the sensor stays unknown rather than reporting zero.
func (b *boardTemp) sample(now time.Time) {
	if b == nil || b.sensor == nil {
		return
	}
	b.mu.Lock()
	if !b.at.IsZero() && now.Sub(b.at) < boardTempEvery {
		b.mu.Unlock()
		return
	}
	r := b.reader.ThermalZone(boardTempZone)
	if !r.Known {
		b.mu.Unlock()
		return
	}
	b.at = now
	b.mu.Unlock()
	b.sensor.Set(float32(r.Value))
}
