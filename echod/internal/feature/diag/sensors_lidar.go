//go:build dot && lidar

package diag

import (
	"context"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/HuskerMinion/techo5/echod/internal/hardware/metrics"
	"github.com/HuskerMinion/techo5/echod/internal/lib/safe"
)

// lidarTempChip identifies one of the three I2C temperature sensors on lidar (mt8516-amazon-lidar.dts):
//   - i2c0 0x48: TI TMP108
//   - i2c2 0x48: TI TMP112
//   - i2c2 0x4a: TI TMP108
//
// TODO: Identify the physical PCB location of each temperature sensor (0-0048 TMP108, 2-0048 TMP112,
// 2-004a TMP108) on a lidar unit if more descriptive Home Assistant sensor names are desired.
type lidarTempChip struct {
	addr   string
	driver string
	sensor *esphome.Sensor
}

// lidarTempEvery is how often the board's three I2C temperature sensors are polled in the background.
// A variable so unit tests can shorten it.
var lidarTempEvery = time.Minute

// lidarSensors exposes lidar's ambient light sensor (TSL2540 via IIO, raw visible and IR counts, not
// calibrated lux) and its three I2C hwmon temperature sensors (two TMP108, one TMP112) to Home Assistant.
type lidarSensors struct {
	reader  metrics.Reader
	visible *esphome.Sensor
	ir      *esphome.Sensor
	temps   []lidarTempChip
}

func newLidarSensors(r metrics.Reader) *lidarSensors {
	tempSensor := func(id, name string) *esphome.Sensor {
		return &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: id,
				Name:     name,
				Icon:     "mdi:thermometer",
				Category: esphome.CategoryDiagnostic,
			},
			Unit:        "°C",
			DeviceClass: "temperature",
			StateClass:  esphome.StateClassMeasurement,
			Decimals:    1,
		}
	}
	return &lidarSensors{
		reader: r,
		visible: &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: "ambient_light_visible",
				Name:     "Ambient light visible",
				Icon:     "mdi:brightness-6",
				Category: esphome.CategoryDiagnostic,
			},
			StateClass: esphome.StateClassMeasurement,
			Decimals:   0,
		},
		ir: &esphome.Sensor{
			Base: esphome.Base{
				ObjectID: "ambient_light_ir",
				Name:     "Ambient light IR",
				Icon:     "mdi:brightness-6",
				Category: esphome.CategoryDiagnostic,
			},
			StateClass: esphome.StateClassMeasurement,
			Decimals:   0,
		},
		temps: []lidarTempChip{
			{addr: "0-0048", driver: "tmp108", sensor: tempSensor("board_temperature_tmp108_0_0048", "Board temperature (TMP108 0-0048)")},
			{addr: "2-0048", driver: "tmp112", sensor: tempSensor("board_temperature_tmp112_2_0048", "Board temperature (TMP112 2-0048)")},
			{addr: "2-004a", driver: "tmp108", sensor: tempSensor("board_temperature_tmp108_2_004a", "Board temperature (TMP108 2-004a)")},
		},
	}
}

func (s *lidarSensors) entities() []esphome.Entity {
	if s == nil {
		return nil
	}
	out := make([]esphome.Entity, 0, 2+len(s.temps))
	out = append(out, s.visible, s.ir)
	for _, t := range s.temps {
		out = append(out, t.sensor)
	}
	return out
}

func (s *lidarSensors) start(ctx context.Context) {
	if s == nil {
		return
	}
	safe.Go("lidar light sensor", func() { s.followLight(ctx) })
	safe.Go("lidar temperature sensors", func() { s.pollTemps(ctx) })
}

func (s *lidarSensors) sample() {
	if s == nil {
		return
	}
	s.sampleLight()
	s.sampleTemps()
}

func (s *lidarSensors) sampleLight() {
	vis, ir := s.reader.TSL2540Raw()
	set(s.visible, vis)
	set(s.ir, ir)
}

func (s *lidarSensors) sampleTemps() {
	for _, t := range s.temps {
		set(t.sensor, s.reader.I2CHwmonTemp(t.addr, t.driver))
	}
}

// followLight publishes raw visible and IR counts as room lighting changes, using the same
// rate-limiting cadence as lux_dot.go.
func (s *lidarSensors) followLight(ctx context.Context) {
	s.sampleLight()
	t := time.NewTicker(luxPoll)
	defer t.Stop()
	var sent time.Time
	var between time.Duration
	for {
		var now time.Time
		select {
		case <-ctx.Done():
			return
		case now = <-t.C:
		}
		if now.Sub(sent) < luxGap(between) {
			continue
		}
		vis, ir := s.reader.TSL2540Raw()
		changed := false
		if vis.Known && luxWorthSending(float64(s.visible.Get()), vis.Value) {
			s.visible.Set(float32(vis.Value))
			changed = true
		}
		if ir.Known && luxWorthSending(float64(s.ir.Get()), ir.Value) {
			s.ir.Set(float32(ir.Value))
			changed = true
		}
		if !changed {
			continue
		}
		if !sent.IsZero() {
			between = now.Sub(sent)
		}
		sent = now
	}
}

func (s *lidarSensors) pollTemps(ctx context.Context) {
	for {
		s.sampleTemps()
		t := time.NewTimer(lidarTempEvery)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}
